// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/host"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/impact/reverse"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// queryHandlerTracer opens the impact routes' own handler spans. It is a
// package var so a non-parallel test can swap in a recording tracer.
var queryHandlerTracer = tracing.HandlerTracer()

// Handler serves HTTP endpoints for impact analysis queries including
// blast radius, change surface, resource-to-code tracing, and dependency paths.
type Handler struct {
	Neo4j   querycontract.GraphQuery
	Content querycontract.ContentStore
	Profile querycontract.QueryProfile
	Logger  *slog.Logger
	// Instruments backs operator-facing metrics for degraded-but-successful
	// impact reads, e.g. QueryK8sSelectCandidateScanTruncated when a
	// deployment-trace directed SELECTS candidate scan is truncated at the
	// repository entity limit (#5363). Nil is tolerated (metric emission is
	// skipped) so tests can construct Handler without wiring the full
	// telemetry stack.
	Instruments *telemetry.Instruments
	// KubernetesPodTemplates is the Postgres-backed identity-bound
	// kubernetes_live.pod_template read model. When non-nil,
	// trace_deployment_chain probes it (via fetchWorkloadLiveEvidence) for a
	// live pod matching the traced workload's OWN declared ArgoCD identity
	// (argocd.argoproj.io/tracking-id) to promote the deployment truth tier
	// from config_only to runtime_confirmed (#5471 codex P1). Nil is
	// tolerated (tests, unwired profiles) and degrades gracefully to
	// config-only classification.
	//
	// This replaced an earlier KubernetesCorrelations-backed probe
	// (kubernetes.PostgresCorrelationStore) that promoted on an
	// image-digest-only match with no binding to the traced workload's own
	// identity -- two workloads sharing a base image digest could promote
	// one workload on another's live row. KubernetesPodTemplates fixes that
	// by requiring an identity match first.
	KubernetesPodTemplates deployment.KubernetesPodTemplateStore
	// ECSTasks reads active AWS service and task facts for an exact service ARN
	// already bound to the traced workload's graph-backed cloud evidence.
	ECSTasks deployment.ECSTaskStore
	// CodeSurface runs the code-topic-coupled half of change-surface
	// resolution (fetch topic rows, bind grants, shape files/symbols/
	// evidence groups). It is an interface, not a method set, because the
	// implementation needs lane-A codeTopic* types that cannot cross
	// into this package (#6060 lane B). Wiring injects the root adapter;
	// tests inject fakes. B2-FOLLOWUP: collapse back into Handler
	// methods when lane A exports codeTopic*.
	CodeSurface ChangeSurfaceCodeBackend
	// TraceContext runs deployment-trace context enrichment, which builds
	// a B5-entity handler internally. Same interface-indirection rationale
	// as CodeSurface: entity construction cannot cross into this package.
	TraceContext DeploymentTraceContextProvider
	// PathProbe decodes raw graph path projections (nodes(path) and
	// relationships(path) values, which embed driver structs) into anchors
	// and hop provenance. It is an interface because the decoding switches
	// on the Neo4j driver types, and only the query root may import the
	// driver (depguard query-no-graph-driver). Unlike
	// CodeSurface and TraceContext this indirection is permanent, not a
	// B2-FOLLOWUP: the driver seam stays in root by rule. Wiring injects
	// the root adapter; tests inject fakes.
	PathProbe PathProbeBackend
	// LiveKubernetes attaches the live objects bridged to a CloudResource or
	// DNSRecord anchor; the zero value attaches nothing.
	LiveKubernetes kubernetes.LiveEnricher
	// Observability attaches bounded dashboards, alert rules, firing counts,
	// and OBSERVED_CALLS for resolved targets; the zero value attaches nothing.
	Observability obsassets.ObservabilityEnricher
	// IncidentFleet attaches bounded PagerDuty and incident context for
	// resolved targets; the zero value attaches nothing.
	IncidentFleet incident.FleetEnricher
}

// Default backends used when a handler leaves the interface fields above
// unset. Package query assigns the production adapters in an init function,
// so the cmd wirings (which construct Handler with only the store
// fields) keep working unchanged; tests in this package inject fakes
// per-handler and never touch these globals.
var (
	// DefaultCodeSurface backs Handler.CodeSurface when unset.
	DefaultCodeSurface ChangeSurfaceCodeBackend
	// DefaultTraceContext backs Handler.TraceContext when unset.
	DefaultTraceContext DeploymentTraceContextProvider
	// DefaultPathProbe backs Handler.PathProbe when unset.
	DefaultPathProbe PathProbeBackend
)

func (h *Handler) codeSurface() ChangeSurfaceCodeBackend {
	if h != nil && h.CodeSurface != nil {
		return h.CodeSurface
	}
	return DefaultCodeSurface
}

func (h *Handler) traceContext() DeploymentTraceContextProvider {
	if h != nil && h.TraceContext != nil {
		return h.TraceContext
	}
	return DefaultTraceContext
}

func (h *Handler) pathProbe() PathProbeBackend {
	if h != nil && h.PathProbe != nil {
		return h.PathProbe
	}
	return DefaultPathProbe
}

// ChangeSurfaceCodeBackend fetches and shapes change-surface code evidence
// (topic rows plus changed-path symbols) for one investigation request.
// fetchPathSymbols is the caller's bound changeSurfacePathSymbols method:
// the adapter calls it under the same changed-paths guard the method form
// used, so behavior is identical with the lane-A-coupled fetch living in
// root. See #6060.
type ChangeSurfaceCodeBackend interface {
	FetchCodeSurface(
		ctx context.Context,
		h *Handler,
		req ChangeSurfaceInvestigationRequest,
		fetchPathSymbols func(context.Context, ChangeSurfaceInvestigationRequest) ([]map[string]any, bool, error),
	) (map[string]any, error)
}

// DeploymentTraceContextProvider enriches a deployment-trace request with
// service workload context. The production implementation builds a
// B5-entity handler, which cannot be named from this package. See #6060.
type DeploymentTraceContextProvider interface {
	FetchServiceTraceContext(
		ctx context.Context,
		graph querycontract.GraphQuery,
		content querycontract.ContentStore,
		logger *slog.Logger,
		instruments *telemetry.Instruments,
		serviceName string,
		traceOptions TraceEnrichmentConfig,
	) (map[string]any, error)
	// BuildServiceDeploymentOverview shapes the service deployment overview
	// for a workload context. It lives on this interface (rather than as a
	// shared helper) because the shaping reuses the service-story build
	// context, which cannot cross into this package either.
	BuildServiceDeploymentOverview(workloadContext map[string]any) map[string]any
}

// PathProbeBackend decodes raw graph path projections for the by-id
// impact reads (trace-resource-to-code, explain-dependency-path, and the
// resource-investigation hop reader). nodes(path) and relationships(path)
// values embed Neo4j driver structs, and only the query root may import the
// driver, so the production implementation lives in root and this package
// reaches it through the interface. See the PathProbe field.
type PathProbeBackend interface {
	// ResolveAnchor resolves a by-id node to its canonical label.
	ResolveAnchor(
		ctx context.Context,
		reader querycontract.GraphQuery,
		idParam, id string,
	) (*deployment.ResolvedImpactAnchor, error)
	// ResolveAnchorCandidates resolves an id or name to every anchor-label
	// node carrying it (bounded, deterministic order), for a scoped caller.
	ResolveAnchorCandidates(
		ctx context.Context,
		reader querycontract.GraphQuery,
		idParam, id string,
	) ([]deployment.ResolvedImpactAnchor, error)
	// TraceHops builds trace-resource-to-code hop provenance from a raw
	// relationships(path) value.
	TraceHops(relsRaw any) []map[string]any
	// DependencyHops builds explain-dependency-path hop provenance from raw
	// nodes(path) and relationships(path) values.
	DependencyHops(nodesRaw, relsRaw any) []map[string]any
	// PathHasNodes reports whether a raw nodes(path) value holds any node.
	PathHasNodes(nodesRaw any) bool
	// PathNodes decodes a raw nodes(path) value into ordered node identities
	// (id, uid, name, repo_id, labels, and resource type fields) for path checks.
	// An element it cannot decode yields a zero identity in its place, which
	// the check denies.
	PathNodes(nodesRaw any) []deployment.ImpactNodeIdentity
	// ResourceInvestigationHops builds resource-investigation hop maps from
	// a raw relationships(path) value.
	ResourceInvestigationHops(relsRaw any) []map[string]any
}

// Mount registers impact analysis routes on the given mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/impact/trace-deployment-chain", h.TraceDeploymentChain)
	mux.HandleFunc("POST /api/v0/impact/deployment-config-influence", h.investigateDeploymentConfigInfluence)
	mux.HandleFunc("POST /api/v0/impact/blast-radius", h.findBlastRadius)
	mux.HandleFunc("POST /api/v0/impact/change-surface", h.findChangeSurface)
	mux.HandleFunc("POST /api/v0/impact/change-surface/investigate", h.investigateChangeSurface)
	mux.HandleFunc("POST /api/v0/impact/pre-change", h.preChangeImpact)
	mux.HandleFunc("POST /api/v0/impact/developer-change-plan", h.developerChangePlan)
	mux.HandleFunc("POST /api/v0/impact/contracts", h.contractImpact)
	mux.HandleFunc("POST /api/v0/impact/entity-map", h.entityMap)
	mux.HandleFunc("POST /api/v0/impact/resource-investigation", h.investigateResource)
	mux.HandleFunc("POST /api/v0/impact/trace-resource-to-code", h.traceResourceToCode)
	mux.HandleFunc("POST /api/v0/impact/explain-dependency-path", h.explainDependencyPath)
	mux.HandleFunc("POST /api/v0/impact/trace-exposure-path", h.traceExposurePath)
	mux.HandleFunc("POST /api/v0/impact/host-blast-radius", h.investigateHostBlastRadius)
}

func (h *Handler) investigateHostBlastRadius(w http.ResponseWriter, r *http.Request) {
	host.Serve(w, r, host.Dependencies{
		Neo4j:       h.Neo4j,
		Profile:     h.profile(),
		Instruments: h.Instruments,
		Logger:      h.Logger,
	})
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

// traceResourceToCode traces a resource back to its code repository.
// POST /api/v0/impact/trace-resource-to-code
// Body: {"start": "entity-id", "environment": "production", "max_depth": 8}
func (h *Handler) traceResourceToCode(w http.ResponseWriter, r *http.Request) {
	if querycontract.CapabilityUnsupported(h.profile(), "platform_impact.resource_to_code") {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"resource-to-code tracing requires authoritative platform truth",
			"unsupported_capability",
			"platform_impact.resource_to_code",
			h.profile(),
			querycontract.RequiredProfile("platform_impact.resource_to_code"),
		)
		return
	}

	var req struct {
		Start       string `json:"start"`
		Environment string `json:"environment"`
		MaxDepth    int    `json:"max_depth"`
		Limit       int    `json:"limit"`
		Offset      int    `json:"offset"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.Start == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "start is required")
		return
	}

	maxDepth, limit, err := normalizeResourceToCodeBounds(req.MaxDepth, req.Limit, req.Offset)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.MaxDepth = maxDepth
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	checker := h.ownershipChecker(ownership.RouteTraceResourceToCode)

	// Resolve the start node via bounded, indexed per-label candidate lookup
	// (#12461). Scoped grants are applied before ambiguity detection; multiple
	// visible matches fail fast with 409 Conflict without running traversal,
	// and an unmatched or empty-grant selector returns fast empty 200 OK.
	anchorStart := time.Now()
	start, ambiguous, err := reverse.ResolveTraceStartAnchor(
		r.Context(), h.Neo4j, checker, access, req.Start,
		func(callCtx context.Context) ([]deployment.ResolvedImpactAnchor, error) {
			return h.pathProbe().ResolveAnchorCandidates(callCtx, h.Neo4j, "start_id", req.Start)
		},
	)
	anchorMS := observeResourceToCodeAnchor(r.Context(), time.Since(anchorStart), start, ambiguous, err)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, "platform_impact.resource_to_code") {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resourceToCodeStartFailedMessage)
		return
	}
	if len(ambiguous) > 1 {
		reverse.WriteTraceAmbiguousStartError(w, r, ambiguous)
		return
	}
	startInfo := map[string]any{"id": req.Start}
	paths := make([]map[string]any, 0)
	rawSaturated, truncated := false, false
	consumed := 0
	if start != nil {
		startInfo = map[string]any{"id": start.ID, "name": start.Name, "labels": start.Labels}
		var handled bool
		paths, rawSaturated, truncated, consumed, handled = h.runTraceToCodePathQuery(w, r, checker, access, start, req.MaxDepth, req.Offset, limit, anchorMS)
		if handled {
			return
		}
	}
	resp := map[string]any{"start": startInfo, "paths": paths, "count": len(paths), "limit": limit, "truncated": truncated}
	if start != nil {
		// The bridge target bindings seek {uid: $uid}; prefer the start's uid
		// and fall back to id, which the cloud writers set equal to uid.
		liveUID := start.UID
		if liveUID == "" {
			liveUID = start.ID
		}
		h.attachLiveKubernetes(r.Context(), resp, append([]string{start.Label}, start.Labels...), liveUID)
		if revErr := attachFirstPageReverseProvenance(r.Context(), h.Neo4j, checker, access, start, req.Offset, limit, resp, &paths); revErr != nil {
			if tracing.WriteGraphReadError(w, r, revErr, "platform_impact.resource_to_code") {
				return
			}
			tracing.WriteServerFailure(w, r, revErr, http.StatusInternalServerError, resourceToCodePathsFailedMessage)
			return
		}
	}
	// After reverse provenance, so returned counts its derived paths; the
	// continuation advances by raw rows consumed, only on a saturated traversal.
	attachImpactPaginationAdvance(resp, len(paths), consumed, limit, req.Offset, rawSaturated)
	if req.Environment != "" {
		resp["environment"] = req.Environment
	}
	if access.Scoped() {
		ownership.Disclose(resp, ownership.WithheldPathsThroughUngrantedNodes)
	}
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(h.profile(), "platform_impact.resource_to_code", querycontract.TruthBasisHybrid, "resolved from resource-to-code graph traversal"))
}

// explainDependencyPath finds and explains the shortest path between two entities.
// POST /api/v0/impact/explain-dependency-path
// Body: {"source": "entity-id", "target": "entity-id", "environment": "production"}
func (h *Handler) explainDependencyPath(w http.ResponseWriter, r *http.Request) {
	if querycontract.CapabilityUnsupported(h.profile(), "platform_impact.dependency_path") {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"dependency path analysis requires full dependency graph truth",
			"unsupported_capability",
			"platform_impact.dependency_path",
			h.profile(),
			querycontract.RequiredProfile("platform_impact.dependency_path"),
		)
		return
	}

	var req struct {
		Source      string `json:"source"`
		Target      string `json:"target"`
		Environment string `json:"environment"`
	}
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.Source == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "source is required")
		return
	}
	if req.Target == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "target is required")
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if req.Source == req.Target && !access.Scoped() {
		querycontract.WriteError(w, http.StatusBadRequest, "source and target must differ")
		return
	}
	checker := h.ownershipChecker(ownership.RouteExplainDependencyPath)

	// Resolve the source and target labels with per-label inline-property anchors
	// (one CALL{UNION} each); a `MATCH (n:A|B|C) WHERE n.id = $id` label-
	// disjunction anchor matches zero rows on the pinned NornicDB build (#5286).
	// A scoped caller's endpoints must both be owned by its grant before any
	// shortestPath runs; otherwise both render the unknown-endpoint 404 (#5167).
	sourceNode, targetNode, err := h.resolveDependencyPathAnchors(r.Context(), checker, access, req.Source, req.Target)
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, "platform_impact.dependency_path") {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, dependencyPathEndpointsFailedMessage)
		return
	}
	if sourceNode == nil || targetNode == nil {
		querycontract.WriteError(w, http.StatusNotFound, "source or target not found")
		return
	}
	if sourceNode.SamePhysicalNode(*targetNode) {
		querycontract.WriteError(w, http.StatusBadRequest, "source and target resolve to the same entity")
		return
	}

	source := map[string]any{"id": sourceNode.ID, "name": sourceNode.Name, "labels": sourceNode.Labels}
	target := map[string]any{"id": targetNode.ID, "name": targetNode.Name, "labels": targetNode.Labels}

	// Single shortestPath clause anchors resolved endpoints and returns raw
	// node and relationship lists for hop construction in Go.
	cypher := fmt.Sprintf(`MATCH path = shortestPath(%s-[*1..8]-%s)
RETURN length(path) AS depth, nodes(path) AS ns, relationships(path) AS rels`,
		sourceNode.Pattern("source", "source_id"), targetNode.Pattern("target", "target_id"))
	// Anchor on the resolved canonical keys (the caller may have passed a
	// name); AnchorValue binds the key each Pattern names (#12428).
	row, err := h.Neo4j.RunSingle(r.Context(), cypher, map[string]any{"source_id": sourceNode.AnchorValue(), "target_id": targetNode.AnchorValue()})
	if err != nil {
		if tracing.WriteGraphReadError(w, r, err, "platform_impact.dependency_path") {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, dependencyPathQueryFailedMessage)
		return
	}

	var pathInfo map[string]any
	var overallConfidence float64
	var overallReason string

	// Check decoded nodes so null shortestPath records remain no-path results.
	pathNodes := h.pathProbe().PathNodes(row["ns"])
	pathVisible := h.pathProbe().PathHasNodes(row["ns"]) && !ownership.ContainsLegacyAppSyncKeyNode(pathNodes)
	if pathVisible && access.Scoped() {
		// Every node on the path, interior included, must be owned; otherwise
		// the answer is indistinguishable from no path.
		filter, ferr := checker.FilterPaths(r.Context(), access, [][]ownership.Node{ownership.FromIdentities(pathNodes)})
		if ferr != nil {
			if tracing.WriteGraphReadError(w, r, ferr, "platform_impact.dependency_path") {
				return
			}
			tracing.WriteServerFailure(w, r, ferr, http.StatusInternalServerError, dependencyPathOwnershipFailedMessage)
			return
		}
		pathVisible = filter.Kept() == 1
	}
	if pathVisible {
		depth := querycontract.IntVal(row, "depth")
		pathInfo = map[string]any{"depth": depth}
		hops := h.pathProbe().DependencyHops(row["ns"], row["rels"])
		pathInfo["hops"] = hops

		confSum := 0.0
		confCount := 0
		reasons := []string{}
		for _, hop := range hops {
			if conf, ok := hop["confidence"].(float64); ok {
				confSum += conf
				confCount++
			}
			if reason := querycontract.StringVal(hop, "reason"); reason != "" {
				reasons = append(reasons, reason)
			}
		}
		if confCount > 0 {
			overallConfidence = confSum / float64(confCount)
		}
		if len(reasons) > 0 {
			overallReason = reasons[0]
			if len(reasons) > 1 {
				overallReason = fmt.Sprintf("%s (and %d more)", reasons[0], len(reasons)-1)
			}
		}
	}

	resp := map[string]any{
		"source": source,
		"target": target,
	}
	if req.Environment != "" {
		resp["environment"] = req.Environment
	}
	if pathInfo != nil {
		resp["path"] = pathInfo
	}
	if overallConfidence > 0 {
		resp["confidence"] = overallConfidence
	}
	if overallReason != "" {
		resp["reason"] = overallReason
	}
	if access.Scoped() {
		ownership.Disclose(resp, ownership.WithheldPathsThroughUngrantedNodes)
	}

	querycontract.WriteSuccess(w, r, http.StatusOK, resp, querycontract.BuildTruthEnvelope(h.profile(), "platform_impact.dependency_path", querycontract.TruthBasisHybrid, "resolved from shortest-path dependency traversal"))
}
