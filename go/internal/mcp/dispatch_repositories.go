// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
	deployconfigtools "github.com/eshu-hq/eshu/go/internal/mcp/deploy/config"
	repodeployedinfratools "github.com/eshu-hq/eshu/go/internal/mcp/repository/deployed/infra"
	runtimedeclarationtools "github.com/eshu-hq/eshu/go/internal/mcp/runtime/declaration"
	terraformtools "github.com/eshu-hq/eshu/go/internal/mcp/terraform"
)

// repositorySummarySelector resolves the repository selector for
// get_repo_summary. repo_id is the canonical field; repo_name is a documented
// backward-compatibility alias for clients that predate repo_id and takes
// effect only when repo_id is absent.
//
// The advertised input schema lists neither field as required so that a
// legacy repo_name-only call passes schema validation under MCP clients that
// honor inputSchema (the OpenAI MCP contract test forbids a top-level
// anyOf/oneOf that would otherwise express "exactly one of"). Because schema
// validation no longer forces a selector, this helper enforces the
// "at least one present" invariant and returns a clear error when both are
// absent instead of building a malformed empty-selector path.
func repositorySummarySelector(args map[string]any) (string, error) {
	selector := str(args, "repo_id")
	if selector == "" {
		selector = str(args, "repo_name")
	}
	if selector == "" {
		return "", fmt.Errorf("repo_id or repo_name is required")
	}
	return selector, nil
}

// runtimeDeclarationRoute adapts the child package's runtime declaration
// request into the root dispatcher's transport route (#8817). It lives here,
// not in a new dispatch_*.go file, to keep the root non-test file count at its
// dirgate pin.
func runtimeDeclarationRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(runtimedeclarationtools.Route(toolName, routecontract.Arguments(args)))
}

func deployConfigRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(deployconfigtools.Route(toolName, routecontract.Arguments(args)))
}

// repoDeployedInfraRoute adapts repository/deployed/infra's trace_repo_to_infrastructure
// selector into the root dispatcher.
func repoDeployedInfraRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(repodeployedinfratools.Route(toolName, routecontract.Arguments(args)))
}

func repositoryRoute(toolName string, args map[string]any) (*routecontract.Request, bool, error) {
	// Families extracted under #6058 answer first. Their tool names are
	// disjoint from the arms below, so this keeps repositoryRoute's own
	// position in resolveRoute and each family's resolution unchanged.
	if route, ok := packageRegistryRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := cicdRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := codeownersRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := runtimeDeclarationRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := adaptChildRoute(terraformtools.Route(toolName, routecontract.Arguments(args))); ok {
		return route, true, nil
	}
	if route, ok := deployConfigRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := repoDeployedInfraRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := secretsIAMRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := observabilityCoverageRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := containerImageRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := supplyChainImpactRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := supplyChainEvidenceRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok, err := supplyChainReadModelRoute(toolName, args); ok {
		return route, true, err
	}
	if route, ok := securityAlertRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := admissionDecisionsRoute(toolName, args); ok {
		return route, true, nil
	}
	if route, ok := kubernetesCorrelationsRoute(toolName, args); ok {
		return route, true, nil
	}
	switch toolName {
	case "list_indexed_repositories":
		query := paginationQuery(args, 100)
		// The name and org filters compose with the grant on the handler; an
		// empty or whitespace-only value means absent and is not forwarded.
		if name := strings.TrimSpace(str(args, "name")); name != "" {
			query["name"] = name
		}
		if org := strings.TrimSpace(str(args, "org")); org != "" {
			query["org"] = org
		}
		// Forward include_stubs when explicitly present so true/false and
		// invalid values reach the handler rather than being silently dropped.
		if raw, present := args["include_stubs"]; present && raw != nil {
			switch value := raw.(type) {
			case bool:
				query["include_stubs"] = strconv.FormatBool(value)
			case string:
				query["include_stubs"] = value
			default:
				query["include_stubs"] = fmt.Sprint(value)
			}
		}
		// Compact is the MCP default when the argument is absent; an
		// explicit value wins, and the handler rejects an unknown one.
		projection := str(args, "projection")
		if projection == "" {
			projection = "compact"
		}
		query["projection"] = projection
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories", Query: query}, true, nil
	case "count_repositories_by_language":
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories/by-language", Query: map[string]string{
			"language": str(args, "language"),
			"limit":    "0",
			"offset":   "0",
		}}, true, nil
	case "list_repositories_by_language":
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories/by-language", Query: map[string]string{
			"language": str(args, "language"),
			"limit":    intString(args, "limit", 100),
			"offset":   intString(args, "offset", 0),
		}}, true, nil
	case "get_repository_language_inventory":
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories/language-inventory", Query: paginationQuery(args, 100)}, true, nil
	case "get_repository_stats":
		repoID := str(args, "repo_id")
		if repoID == "" {
			query := paginationQuery(args, 100)
			query["projection"] = "compact"
			return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories", Query: query}, true, nil
		}
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories/" + url.PathEscape(repoID) + "/stats"}, true, nil
	case "get_repo_context":
		q := map[string]string{"evidence_detail": "handles"}
		// #10654: handles keeps a populated repo context inside the response
		// budget; an explicit value wins, and the handler rejects an unknown
		// one.
		if detail := str(args, "evidence_detail"); detail != "" {
			q["evidence_detail"] = detail
		}
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories/" + url.PathEscape(str(args, "repo_id")) + "/context", Query: q}, true, nil
	case "get_relationship_evidence":
		return &routecontract.Request{Method: "GET", Path: "/api/v0/evidence/relationships/" + url.PathEscape(str(args, "resolved_id"))}, true, nil
	case "list_service_catalog_correlations":
		return serviceCatalogCorrelationsRoute(args), true, nil
	case "get_repo_story":
		q := map[string]string{"evidence_detail": "handles"}
		// #10605: handles keeps a populated repo story inside the response
		// budget; an explicit value wins, and the handler rejects an unknown
		// one.
		if detail := str(args, "evidence_detail"); detail != "" {
			q["evidence_detail"] = detail
		}
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories/" + url.PathEscape(str(args, "repo_id")) + "/story", Query: q}, true, nil
	case "get_repo_summary":
		selector, err := repositorySummarySelector(args)
		if err != nil {
			return nil, true, err
		}
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories/" + url.PathEscape(selector) + "/stats"}, true, nil
	case "get_repository_coverage":
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories/" + url.PathEscape(str(args, "repo_id")) + "/coverage"}, true, nil
	case "get_repository_freshness":
		return &routecontract.Request{Method: "GET", Path: "/api/v0/repositories/" + url.PathEscape(str(args, "repo_id")) + "/freshness", Query: map[string]string{
			"expected_commit": str(args, "expected_commit"),
		}}, true, nil
	default:
		return nil, false, nil
	}
}
