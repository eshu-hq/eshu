// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"

	deadcodetools "github.com/eshu-hq/eshu/go/internal/mcp/code/dead"
	codedivergencetools "github.com/eshu-hq/eshu/go/internal/mcp/code/divergence"
	codeinteltools "github.com/eshu-hq/eshu/go/internal/mcp/code/intel"
	codequalitytools "github.com/eshu-hq/eshu/go/internal/mcp/code/quality"
	contenttools "github.com/eshu-hq/eshu/go/internal/mcp/content"
	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
	entityresolutiontools "github.com/eshu-hq/eshu/go/internal/mcp/entity/resolution"
	iacmanagementtools "github.com/eshu-hq/eshu/go/internal/mcp/iac/management"
	observabilityassettools "github.com/eshu-hq/eshu/go/internal/mcp/observability/assets"
	ownershiptools "github.com/eshu-hq/eshu/go/internal/mcp/ownership"
	resultshape "github.com/eshu-hq/eshu/go/internal/mcp/result/shape"
	securitytools "github.com/eshu-hq/eshu/go/internal/mcp/security"
)

// dispatchTool routes an MCP tool call to the appropriate internal HTTP endpoint.
func dispatchTool(ctx context.Context, handler http.Handler, toolName string, args map[string]any, authHeader string, logger *slog.Logger) (*dispatchResult, error) {
	return dispatchToolWithOptions(ctx, handler, toolName, args, authHeader, logger, dispatchOptions{
		timeout:            defaultToolDispatchTimeout,
		responseByteBudget: defaultToolResponseByteBudget,
	})
}

// dispatchToolWithOptions counts the call at entry and runs it. The counter is
// written by a defer opened before any validation, so every ending counts,
// including a timeout, a cancellation, an early refusal, and a panic.
func dispatchToolWithOptions(
	ctx context.Context,
	handler http.Handler,
	toolName string,
	args map[string]any,
	authHeader string,
	logger *slog.Logger,
	options dispatchOptions,
) (result *dispatchResult, err error) {
	call := startDispatchCall(toolName)
	completed := false
	defer func() { call.finish(ctx, result, err, completed) }()
	result, err = runDispatch(ctx, handler, toolName, args, authHeader, logger, options, &call)
	completed = true
	return result, err
}

func runDispatch(
	ctx context.Context,
	handler http.Handler,
	toolName string,
	args map[string]any,
	authHeader string,
	logger *slog.Logger,
	options dispatchOptions,
	call *dispatchCall,
) (*dispatchResult, error) {
	route, err := resolveRoute(toolName, args)
	if err != nil {
		call.routeRejected(err)
		return nil, err
	}

	mode, _ := resultshape.FromContext(ctx)
	mode = resultshape.OrDual(mode)

	timeout := options.timeout
	if timeout <= 0 {
		timeout = defaultToolDispatchTimeout
	}
	dispatchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	logger.Debug("dispatch tool", "tool", toolName, "method", route.Method, "path", route.Path)

	var body io.Reader
	if route.Body != nil {
		encoded, err := json.Marshal(route.Body)
		if err != nil {
			return nil, fmt.Errorf("encode request body: %w", err)
		}
		body = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(dispatchCtx, route.Method, route.Path, body)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/eshu.envelope+json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	// Set query parameters
	if len(route.Query) > 0 {
		q := req.URL.Query()
		for k, v := range route.Query {
			q.Set(k, v)
		}
		req.URL.RawQuery = q.Encode()
	}

	if err := dispatchCtx.Err(); err != nil {
		return nil, dispatchContextError(toolName, timeout, err, logger)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if err := dispatchCtx.Err(); err != nil {
		// #7008: a handler that answered its own deadline with a bounded
		// partial envelope (deadline_truncated) already wrote the useful
		// truth into the recorder; surface it instead of the data-nil
		// timeout error. Anything else keeps the error-only verdict.
		if errors.Is(err, context.DeadlineExceeded) {
			if partial, ok := deadlinePartialDispatchResult(rec, toolName, mode, options.responseByteBudget, logger); ok {
				call.partialAnswer()
				return partial, nil
			}
		}
		return nil, dispatchContextError(toolName, timeout, err, logger)
	}

	if rec.Code >= 300 && rec.Code < 400 {
		// No MCP-reachable route redirects on purpose, so a 3xx means the
		// request never reached its handler (#8772). Warn before the body is
		// parsed so an envelope-shaped redirect body logs too, and an operator
		// can find the route builder that produced it.
		logger.Warn("mcp tool dispatch got a redirect, not a handler answer",
			"tool", toolName, "status", rec.Code, "path", route.Path,
			"location", rec.Header().Get("Location"))
	}

	if envelope, ok := parseCanonicalEnvelope(rec.Body.Bytes()); ok {
		return applyResponseBudget(&dispatchResult{
			Value:    envelope,
			Envelope: envelope,
			IsError:  !dispatchStatusSucceeded(rec.Code),
			Shape:    mode,
		}, toolName, options.responseByteBudget, logger), nil
	}

	if !dispatchStatusSucceeded(rec.Code) {
		return nil, fmt.Errorf("HTTP %d: %s", rec.Code, rec.Body.String())
	}

	// The structured MCP field is an object. Preserve non-object JSON as raw
	// bytes so integers and exponent forms survive the HTTP-to-MCP boundary.
	// Dual retains its historical decoding and wire layout.
	if mode == resultshape.Structured {
		body := bytes.TrimSpace(rec.Body.Bytes())
		// Object-shaped answers take the existing single unmarshal below.
		// Validate only non-object candidates before retaining raw JSON.
		if len(body) == 0 || body[0] != '{' {
			if !json.Valid(body) {
				return applyResponseBudget(&dispatchResult{
					Value: rec.Body.String(), NonObjectEncoding: "text", Shape: mode,
				}, toolName, options.responseByteBudget, logger), nil
			}
			return applyResponseBudget(&dispatchResult{
				Value: json.RawMessage(bytes.Clone(body)), NonObjectEncoding: "json", Shape: mode,
			}, toolName, options.responseByteBudget, logger), nil
		}
	}

	var result any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		encoding := ""
		if mode == resultshape.Structured {
			encoding = "text"
		}
		return applyResponseBudget(&dispatchResult{
			Value: rec.Body.String(), NonObjectEncoding: encoding, Shape: mode,
		}, toolName, options.responseByteBudget, logger), nil
	}
	return applyResponseBudget(&dispatchResult{Value: result, Shape: mode}, toolName, options.responseByteBudget, logger), nil
}

// resolveRoute maps a tool name and its arguments to an internal HTTP route.
// A route whose path carries an empty segment (a required id argument left
// empty) is refused here with an error naming the missing argument, before any
// request is built: the mux would answer that "//" path with a 307 redirect,
// and the handler would never run (#8772).
func resolveRoute(toolName string, args map[string]any) (*routecontract.Request, error) {
	route, err := selectRoute(toolName, args)
	if err != nil {
		return nil, err
	}
	if err := rejectEmptyPathSegment(toolName, args, route); err != nil {
		return nil, err
	}
	return route, nil
}

// selectRoute picks the route for a tool by walking the family selectors and
// the root switch; resolveRoute validates what it returns.
func selectRoute(toolName string, args map[string]any) (*routecontract.Request, error) {
	if route, ok := documentationRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := cloudInventoryRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok, err := cloudDNSRecordsRoute(toolName, args); ok {
		return route, err
	}
	if route, ok := ssmHostInventoryRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := cloudRuntimeDriftRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := semanticEvidenceRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := semanticSearchRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok, err := repositoryRoute(toolName, args); ok {
		return route, err
	}
	if route, ok, err := relationshipEdgesRoute(toolName, args); ok {
		return route, err
	}
	if route, ok, err := repositoryFilesRoute(toolName, args); ok {
		return route, err
	}
	if route, ok := ecosystemRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := compareRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := freshnessRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := queryPlaybookRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := investigationWorkflowRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := investigationPacketRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := visualizationRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok, err := statusRoute(toolName, args); ok {
		return route, err
	}
	if route, ok := askRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := codeFlowRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := codeIntelRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := deadCodeRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := codeQualityRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := codeDivergenceRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := entityResolutionRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := iacManagementRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := iacResourceRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := contentRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok, err := codeRelationshipRoute(toolName, args); ok {
		return route, err
	}
	if route, ok := infraResourceSearchRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok := infraInventoryRoute(toolName, args); ok {
		return route, nil
	}
	if route, ok, err := serviceContextRoute(toolName, args); ok {
		return route, err
	}
	if route, ok := replatformingRoute(toolName, args); ok {
		return route, nil
	}
	switch toolName {
	// ── Code ──
	case "investigate_import_dependencies":
		return &routecontract.Request{Method: "POST", Path: "/api/v0/code/imports/investigate", Body: importDependencyBody(args)}, nil
	case "investigate_hardcoded_secrets":
		return &routecontract.Request{Method: "POST", Path: "/api/v0/code/security/secrets/investigate", Body: map[string]any{
			"repo_id":            str(args, "repo_id"),
			"language":           str(args, "language"),
			"finding_kinds":      stringSlice(args, "finding_kinds"),
			"include_suppressed": boolOr(args, "include_suppressed", false),
			"limit":              intOr(args, "limit", 25),
			"offset":             intOr(args, "offset", 0),
		}}, nil
	case "list_aws_runtime_drift_findings":
		return &routecontract.Request{Method: "POST", Path: "/api/v0/aws/runtime-drift/findings", Body: awsRuntimeDriftFindingsBody(args)}, nil
	case "execute_cypher_query":
		return &routecontract.Request{Method: "POST", Path: "/api/v0/code/cypher", Body: map[string]any{
			"cypher_query": str(args, "cypher_query"),
			"limit":        intOr(args, "limit", 100),
		}}, nil
	case "visualize_graph_query":
		return &routecontract.Request{Method: "POST", Path: "/api/v0/code/visualize", Body: map[string]any{
			"cypher_query": str(args, "cypher_query"),
			"limit":        intOr(args, "limit", 100),
		}}, nil
	case "search_registry_bundles":
		return &routecontract.Request{Method: "POST", Path: "/api/v0/code/bundles", Body: map[string]any{
			"query":       str(args, "query"),
			"ecosystem":   str(args, "ecosystem"),
			"unique_only": boolOr(args, "unique_only", false),
			"limit":       intOr(args, "limit", 50),
		}}, nil

	// ── Entities ──
	case "get_workload_context":
		q := map[string]string{"evidence_detail": "handles"}
		if env := str(args, "environment"); env != "" {
			q["environment"] = env
		}
		// #7129: handles keeps a populated service inside the response budget;
		// an explicit value wins, and the handler rejects an unknown one.
		if detail := str(args, "evidence_detail"); detail != "" {
			q["evidence_detail"] = detail
		}
		return &routecontract.Request{Method: "GET", Path: "/api/v0/workloads/" + url.PathEscape(str(args, "workload_id")) + "/context", Query: q}, nil
	case "get_workload_story":
		q := map[string]string{}
		if env := str(args, "environment"); env != "" {
			q["environment"] = env
		}
		return &routecontract.Request{Method: "GET", Path: "/api/v0/workloads/" + url.PathEscape(str(args, "workload_id")) + "/story", Query: q}, nil
	case "get_incident_context":
		incidentID := str(args, "provider_incident_id")
		if incidentID == "" {
			incidentID = str(args, "incident_id")
		}
		return &routecontract.Request{Method: "GET", Path: "/api/v0/incidents/" + url.PathEscape(incidentID) + "/context", Query: map[string]string{
			"provider":   str(args, "provider"),
			"scope_id":   str(args, "scope_id"),
			"service_id": str(args, "service_id"),
			"since":      str(args, "since"),
			"until":      str(args, "until"),
			"limit":      intString(args, "limit", 25),
		}}, nil
	case "list_work_item_evidence":
		return &routecontract.Request{Method: "GET", Path: "/api/v0/work-items/evidence", Query: map[string]string{
			"scope_id":              str(args, "scope_id"),
			"project_key":           str(args, "project_key"),
			"work_item_key":         str(args, "work_item_key"),
			"provider_work_item_id": str(args, "provider_work_item_id"),
			"external_url":          str(args, "external_url"),
			"url_fingerprint":       str(args, "url_fingerprint"),
			"observed_after":        str(args, "observed_after"),
			"after_fact_id":         str(args, "after_fact_id"),
			"limit":                 intString(args, "limit", 25),
		}}, nil

	default:
		if r, ok := adaptChildRoute(securitytools.Route(toolName, routecontract.Arguments(args))); ok {
			return r, nil
		}
		if r, ok := observabilityAndIncidentFleetRoute(toolName, args); ok {
			return r, nil
		}
		if r, ok := adaptChildRoute(ownershiptools.Route(toolName, routecontract.Arguments(args))); ok {
			return r, nil
		}
		// Impact-analysis request selection lives in internal/mcp/impact and
		// reaches dispatch through the impactRoute adapter in
		// dispatch_impact.go, consulted here in the default case — the same
		// point in the chain that the family occupied before the extraction.
		if r, ok := impactRoute(toolName, args); ok {
			return r, nil
		}
		return nil, fmt.Errorf("%w: %s", errUnknownTool, toolName)
	}
}

// observabilityAndIncidentFleetRoute delegates fleet observability asset tools
// and fleet incident/PagerDuty tools (#12237) without adding another root file.
func observabilityAndIncidentFleetRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	if r, ok := adaptChildRoute(observabilityassettools.Route(toolName, routecontract.Arguments(args))); ok {
		return r, true
	}
	return incidentFleetRoute(toolName, args)
}

// deadCodeRoute adapts internal/mcp/code/dead into the root dispatcher.
func deadCodeRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(deadcodetools.Route(toolName, routecontract.Arguments(args)))
}

// codeQualityRoute adapts the child package's complexity/quality request
// selection into the root dispatcher's transport route. The family's three
// arms lived in this file's own switch before the extraction; the delegation
// sits with the other route delegations ahead of the switch, which changes
// nothing a caller can observe because every arm in the chain claims tool
// names exactly and no other arm claims these three. The adapter lives here
// rather than in a new dispatch file so the root non-test file set stays at
// its dirgate pin.
func codeQualityRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(codequalitytools.Route(toolName, routecontract.Arguments(args)))
}

// codeDivergenceRoute adapts the child package's divergence request
// selection into the root dispatcher's transport route, exactly as
// codeQualityRoute above adapts its family: same delegation position
// discipline (family-grouped, after quality), same dirgate reason for
// living in this file. The adapter claims tool names exactly and no other
// arm claims these two.
func codeDivergenceRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(codedivergencetools.Route(toolName, routecontract.Arguments(args)))
}

// entityResolutionRoute adapts the child package's entity-resolution request
// selection into the root dispatcher's transport route, exactly as
// deadCodeRoute and codeQualityRoute above adapt theirs: same former-switch
// arms, same delegation position, same dirgate reason for living in this
// file. search_entity_content is not part of this family — its body comes
// entirely from contentSearchBody, shared with search_file_content, and that
// pair now lives together in the content child reached through
// contentRoute below.
func entityResolutionRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(entityresolutiontools.Route(toolName, routecontract.Arguments(args)))
}

// codeIntelRoute adapts the child package's code-intelligence request
// selection into the root dispatcher's transport route, exactly as
// deadCodeRoute, codeQualityRoute, and entityResolutionRoute above adapt
// theirs: same former-switch arms, same delegation position, same dirgate
// reason for living in this file. search_entity_content is not part of this
// family either; see the codeintel package doc for why, and contentRoute
// below for where it lives now.
func codeIntelRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(codeinteltools.Route(toolName, routecontract.Arguments(args)))
}

// contentRoute adapts the child package's content request selection into
// the root dispatcher's transport route, exactly as deadCodeRoute,
// codeQualityRoute, entityResolutionRoute, and codeIntelRoute above adapt
// theirs: same former-switch arms (get_file_content, get_file_lines,
// build_evidence_citation_packet, search_file_content, and
// search_entity_content lived in this file's own "── Content ──" switch
// section before the extraction), same delegation position, same dirgate
// reason for living in this file. get_entity_content stays in
// entityResolutionRoute above rather than joining this family — its
// registration is grouped with these five in tools_content.go, but its
// routing shares no helper with them.
func contentRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(contenttools.Route(toolName, routecontract.Arguments(args)))
}

// iacManagementRoute adapts the child package's IaC-management request
// selection into the root dispatcher's transport route, exactly as
// deadCodeRoute, codeQualityRoute, entityResolutionRoute, and codeIntelRoute
// above adapt theirs: same former-switch arms, same delegation position,
// same dirgate reason for living in this file. compose_replatforming_plan
// and get_replatforming_rollups moved to the sibling replatforming child,
// reached through the replatformingRoute adapter in dispatch_iac.go.
// list_aws_runtime_drift_findings stays in the switch below rather than
// joining either family — it builds its body from its own root helper in
// dispatch_iac.go that no tool in either child package shares.
func iacManagementRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	return adaptChildRoute(iacmanagementtools.Route(toolName, routecontract.Arguments(args)))
}

// adaptChildRoute converts a child selector's dependency-neutral request and
// handled flag into the root dispatcher's transport route, passing the shared contract value through so the in-file adapters above cannot
// drift from one another.
func adaptChildRoute(request routecontract.Request, handled bool) (*routecontract.Request, bool) {
	if !handled {
		return nil, false
	}
	return &request, true
}
