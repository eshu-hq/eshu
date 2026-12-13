// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/query/infra/fulltext"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

const infraSearchMaxLimit = 200

// InfraHandler serves HTTP endpoints for querying infrastructure resources
// and relationships from the Neo4j canonical graph.
type InfraHandler struct {
	// GraphBackend selects the Cypher dialect for the scoped search and
	// relationship reads (#7215). Only querycontract.GraphBackendNeo4j selects
	// the hoisted list-EXISTS grant predicate; every other value, including the
	// zero value, keeps the SHAPE-A inline-map statements NornicDB is proven on,
	// because the list-EXISTS form is a documented whole-graph leak there.
	GraphBackend   querycontract.GraphBackend
	Neo4j          GraphQuery
	Aggregates     InfraResourceAggregateStore
	CloudResources CloudResourceListStore
	Profile        QueryProfile
	Instruments    *telemetry.Instruments
	// EcosystemSummaries is the batch summary store behind the dependency
	// graph read; nil omits summary fields instead of claiming zero counts.
	EcosystemSummaries EcosystemRepositorySummaryStore
	// Logger carries the dependency graph truncation warning; nil uses slog.Default.
	Logger *slog.Logger
	// SearchKey selects the #7245 infra_search_key_ft read for free-text
	// searches on Neo4j when ESHU_INFRA_SEARCH_KEY_READ is on and the index is
	// ready. Nil keeps every search on the legacy per-label statement.
	SearchKey *fulltext.Reader

	relationshipBreakdownOnce  sync.Once
	relationshipBreakdownSlots chan struct{}
}

var infraCategoryLabels = map[string][]string{
	"k8s": {
		"K8sResource",
		"KustomizeOverlay",
	},
	"terraform": {
		"TerraformResource",
		"TerraformStateResource",
		"TerraformModule",
		"TerraformVariable",
		"TerraformOutput",
		"TerraformDataSource",
		"TerraformProvider",
		"TerraformLocal",
		"TerraformBackend",
		"TerraformImport",
		"TerraformMovedBlock",
		"TerraformRemovedBlock",
		"TerraformCheck",
		"TerraformLockProvider",
		"TerraformBlock",
		"TerragruntConfig",
		"TerragruntDependency",
		"CloudFormationResource",
	},
	"argocd": {
		"ArgoCDApplication",
		"ArgoCDApplicationSet",
	},
	// A Crossplane Claim is edge-only (issue #5347): it stays a K8sResource
	// node and the SATISFIED_BY edge to its CrossplaneXRD is the
	// classification, so no node ever carries a CrossplaneClaim label. The
	// crossplane category therefore lists only the labels a Claim search can
	// actually match (issue #5478); it is not itself dead — XRDs and
	// Compositions are live materialized labels.
	"crossplane": {
		"CrossplaneXRD",
		"CrossplaneComposition",
	},
	"helm": {
		"HelmChart",
		"HelmValues",
	},
	"cloud": {
		"CloudResource",
	},
}

// allInfraLabels aliases the querycontract taxonomy so existing root call
// sites and tests keep working; the single home moved there for #6060 so the
// impact/ subpackage can gate interpolated Cypher labels without importing
// the root package.
var allInfraLabels = querycontract.AllInfraLabels

// infraGraphOnlyLabels are the infra labels the aggregate routes read wholly
// from the graph, even after the Postgres read model is backfilled (#6793):
// CloudResource and TerraformStateResource have no content_entities row,
// because other collectors write them. A test pins that these, plus
// storage/postgres/infra/inventory.Labels, partition allInfraLabels exactly.
var infraGraphOnlyLabels = []string{
	"CloudResource",
	"TerraformStateResource",
}

// infraMixedWriterGraphSource maps each read-model label that also has a
// non-content writer to that writer's evidence_source. The table holds the
// label's content-derived nodes; the graph read adds only the other writer's
// nodes, through `WHERE n.evidence_source = $graph_writer_evidence_source`,
// which the tf_module_evidence_source / tf_output_evidence_source indexes turn
// into a seek. Reading the whole label from the graph instead would scan every
// node of it on every request.
var infraMixedWriterGraphSource = map[string]string{
	"TerraformModule": "projector/tfstate",
	"TerraformOutput": "projector/tfstate",
}

// infraMixedWriterEvidenceSource is the single evidence_source value bound as
// $graph_writer_evidence_source; a test pins that every entry of
// infraMixedWriterGraphSource uses it.
const infraMixedWriterEvidenceSource = "projector/tfstate"

// infraSearchReturnColumns is the single source of truth for
// searchResources's result columns. Both the per-label CALL branch's inner
// RETURN and the outer RETURN's column list are generated from this slice
// (see infraSearchReturnExprs), so they cannot drift out of sync — a
// mismatch would make NornicDB fail the whole query at runtime with
// "Variable not defined", a failure the unit tests using
// recordingInfraGraphReader cannot catch since they assert on the generated
// query text without executing it against a backend.
var infraSearchReturnColumns = []string{
	"id", "name", "labels", "kind", "provider", "source_system", "environment",
	"source", "config_path", "resource_type", "resource_service",
	"resource_category", "resource_id", "arn", "account_id", "region", "service_kind",
	"running_image_ref", "running_image_digest",
}

var infraSearchReturnColumnExprs = map[string]string{
	"id":                "coalesce(n.id, n.uid, '')",
	"name":              "coalesce(n.name, '')",
	"labels":            "labels(n)",
	"kind":              "coalesce(n.kind, '')",
	"provider":          "coalesce(n.provider, '')",
	"source_system":     "coalesce(n.source_system, '')",
	"environment":       "coalesce(n.environment, '')",
	"source":            "coalesce(n.source, n.source_system, '')",
	"config_path":       "coalesce(n.config_path, '')",
	"resource_type":     "coalesce(n.resource_type, n.data_type, '')",
	"resource_service":  "coalesce(n.resource_service, n.service_kind, '')",
	"resource_category": "coalesce(n.resource_category, '')",
	"resource_id":       "coalesce(n.resource_id, '')",
	"arn":               "coalesce(n.arn, '')",
	"account_id":        "coalesce(n.account_id, '')",
	"region":            "coalesce(n.region, '')",
	"service_kind":      "coalesce(n.service_kind, '')",
	// running_image_ref/running_image_digest (issue #5450) surface the ECS
	// running-task / Lambda function CloudResource node's deployed image
	// evidence inline. Every other resource_type leaves these props unset, so
	// coalesce to '' matches the rest of this map's absent-value convention.
	"running_image_ref":    "coalesce(n.running_image_ref, '')",
	"running_image_digest": "coalesce(n.running_image_digest, '')",
}

func infraSearchLegacyCloudKeyClause(label string) string {
	if label != "CloudResource" {
		return ""
	}
	return " AND coalesce(n.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(n.data_type, '') <> 'aws_appsync_api_key'"
}

// infraSearchReturnExprs renders infraSearchReturnColumns as "expr as alias"
// pairs for the per-label CALL branch's inner RETURN clause, in the same
// column order the outer RETURN references by alias.
func infraSearchReturnExprs() []string {
	exprs := make([]string, len(infraSearchReturnColumns))
	for i, col := range infraSearchReturnColumns {
		exprs[i] = infraSearchReturnColumnExprs[col] + " as " + col
	}
	return exprs
}

// infraResourceSearchFailedMessage is the fixed body of a failed graph read on
// POST /api/v0/infra/resources/search (#7674). The graph error can quote
// Cypher and hosts, so it goes on the handler span, never into the body.
const infraResourceSearchFailedMessage = "infra resource search failed"

// Mount registers infrastructure query routes on the given mux.
func (h *InfraHandler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/infra/resources/search", h.searchResources)
	mux.HandleFunc("POST /api/v0/infra/relationships", h.getRelationships)
	mux.HandleFunc("GET /api/v0/ecosystem/overview", h.getEcosystemOverview)
	mux.HandleFunc("GET /api/v0/ecosystem/dependency-graph", h.getEcosystemDependencyGraph)
	mux.HandleFunc("POST /api/v0/ecosystem/graph-summary", h.getGraphSummaryPacket)
	mux.HandleFunc("POST /api/v0/relationships/catalog", h.getRelationshipsCatalog)
	mux.HandleFunc("POST /api/v0/relationships/edges", h.getRelationshipEdges)
	h.infraResourceAggregateRoutes(mux)
	h.mountCloudResourceRoutes(mux)
}

func (h *InfraHandler) profile() QueryProfile {
	if h == nil {
		return ProfileProduction
	}
	return NormalizeQueryProfile(string(h.Profile))
}

// searchResources searches infrastructure resources by name, ID, or bounded
// structured filters.
// POST /api/v0/infra/resources/search
// Body: {"query": "...", "kind": "...", "category": "...", "limit": 50}
func (h *InfraHandler) searchResources(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryInfraResourceSearch,
		"POST /api/v0/infra/resources/search",
		"platform_impact.deployment_chain",
	)
	defer span.End()

	if querycontract.CapabilityUnsupported(h.profile(), "platform_impact.deployment_chain") {
		WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"infrastructure search requires authoritative platform truth",
			"unsupported_capability",
			"platform_impact.deployment_chain",
			h.profile(),
			querycontract.RequiredProfile("platform_impact.deployment_chain"),
		)
		return
	}

	var req struct {
		Query            string `json:"query"`
		Kind             string `json:"kind"`
		Category         string `json:"category"`
		Provider         string `json:"provider"`
		Environment      string `json:"environment"`
		ResourceService  string `json:"resource_service"`
		ResourceCategory string `json:"resource_category"`
		Limit            int    `json:"limit"`
		Offset           int    `json:"offset"`
	}
	if err := ReadJSON(r, &req); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Limit < 0 {
		WriteError(w, http.StatusBadRequest, "limit must be >= 0")
		return
	}
	if err := validateInfraSearchOffset(req.Offset); err != nil {
		WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if req.Limit <= 0 {
		req.Limit = 50
	}
	if req.Limit > infraSearchMaxLimit {
		req.Limit = infraSearchMaxLimit
	}
	query := strings.TrimSpace(req.Query)
	kind := strings.TrimSpace(req.Kind)
	category := strings.TrimSpace(req.Category)
	provider := strings.TrimSpace(req.Provider)
	environment := strings.TrimSpace(req.Environment)
	resourceService := strings.TrimSpace(req.ResourceService)
	resourceCategory := strings.TrimSpace(req.ResourceCategory)
	if !infraSearchHasScope(query, kind, category, provider, environment, resourceService, resourceCategory) {
		WriteError(w, http.StatusBadRequest, "query or structured filter is required")
		return
	}

	labels := allInfraLabels
	if category != "" {
		mapped, ok := infraCategoryLabels[strings.ToLower(category)]
		if !ok {
			WriteError(w, http.StatusBadRequest, "unsupported category")
			return
		}
		labels = mapped
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	// Once per read, before any clause is built: infraSearchScopeClause alone
	// rebuilds the SHAPE-A disjunction three times, so emitting from there
	// would count one degraded read as three (#5408).
	recordScopeGrantInlineCap(r.Context(), h.Instruments, access, "infra_search")
	if access.Empty() {
		h.writeEmptyInfraSearch(w, r, req.Limit, req.Offset)
		return
	}

	// The candidate label set is matched with one MATCH(n:Label) branch per
	// label, unioned, instead of a single MATCH(n) scan filtered by an
	// (n:A OR n:B OR ...) predicate. An unlabeled MATCH(n) forces a
	// whole-graph scan on every call regardless of how selective the later
	// AND-conditions are (see docs/public/reference/cypher-performance.md).
	// A MATCH(n:A|B|C) label disjunction is not a safe substitute either:
	// docs/public/reference/nornicdb-pitfalls.md documents that node-label
	// disjunction inside a single MATCH matches zero rows on the pinned
	// NornicDB backend. UNION of single-label branches uses an indexed label
	// scan per branch and sidesteps both defects. Plain UNION (not UNION
	// ALL) is used deliberately: it de-duplicates identical rows, so the
	// result stays exactly one row per node even if a future schema change
	// ever allows a node to carry more than one of these labels.
	//
	// The whole union is wrapped in a CALL {...} subquery, which is load
	// bearing, not stylistic. See docs/public/reference/nornicdb-pitfalls.md
	// ("A Bare Top-Level UNION Returns Nothing When Its First Branch Is
	// Empty"): a bare top-level UNION chain returns zero rows for the ENTIRE
	// query whenever its FIRST branch matches zero rows, even though later
	// branches have real matches. allInfraLabels starts with CloudResource,
	// so any search on a corpus with zero matching CloudResource nodes would
	// have silently returned an empty result for every other label without
	// this wrapper.
	whereExtra := ""
	if query != "" {
		if strings.Contains(query, "::") {
			whereExtra += `
			  AND (
			       coalesce(n.resource_type, n.data_type, '') = $resource_type_query
			       OR coalesce(n.arn, '') = $query
			       OR coalesce(n.resource_id, '') = $query
			)
	`
		} else {
			whereExtra += `
			  AND ` + infraResourceFreeTextPredicate + `
	`
		}
	}

	if kind != "" {
		whereExtra += " AND (n.kind = $kind OR n.resource_type = $kind OR n.data_type = $kind OR n.service_kind = $kind)"
	}
	if provider != "" {
		whereExtra += " AND " + infraSearchProviderFilterPredicate(labels)
	}
	if environment != "" {
		whereExtra += " AND n.environment = $environment"
	}
	if resourceService != "" {
		whereExtra += " AND " + infraSearchResourceServiceFilterPredicate(labels)
	}
	if resourceCategory != "" {
		whereExtra += " AND n.resource_category = $resource_category"
	}
	// #7215: on Neo4j the scoped grant predicate is hoisted out of the
	// branches (infraSearchNeo4jScopedCypherWithOffset); every other backend
	// keeps the per-branch SHAPE-A clause byte for byte.
	neo4jScoped := h.scopeUsesNeo4jDialect(access)
	span.SetAttributes(attribute.String("eshu.infra_scope_dialect", h.infraScopeDialectLabel(access)))
	if !neo4jScoped {
		whereExtra += infraSearchScopeClause(access)
	}

	// infraSearchReturnClause (the CALL block's inner RETURN, per branch) and
	// the outer RETURN's column list are both derived from
	// infraSearchReturnColumns so they cannot drift apart. A mismatch
	// between them would make NornicDB fail the whole query at runtime with
	// "Variable not defined" — a failure the recordingInfraGraphReader-based
	// unit tests cannot catch, since they assert on the generated string
	// without executing it against a backend (flagged in PR #5278 review).
	infraSearchReturnClause := "\n\t\tRETURN " + strings.Join(infraSearchReturnExprs(), ",\n\t\t       ") + "\n\t"
	branches := make([]string, 0, len(labels))
	for _, label := range labels {
		legacyCloudKeyClause := infraSearchLegacyCloudKeyClause(label)
		branches = append(branches, `
		MATCH (n:`+label+`)
		WHERE true`+legacyCloudKeyClause+whereExtra+infraSearchReturnClause)
	}
	cypher := "CALL {" + strings.Join(branches, "\nUNION") + `
	}
	RETURN ` + strings.Join(infraSearchReturnColumns, ", ") + `
		ORDER BY name, id` + infraSearchOffsetClause(req.Offset) + `
		LIMIT $limit
	`
	if neo4jScoped {
		cypher = infraSearchNeo4jScopedCypherWithOffset(labels, whereExtra, req.Offset)
	}

	params := map[string]any{"limit": req.Limit + 1}
	if req.Offset > 0 {
		params["offset"] = req.Offset
	}
	if query != "" {
		params["query"] = query
		params["resource_type_query"] = query
	}
	if kind != "" {
		params["kind"] = kind
	}
	if provider != "" {
		params["provider"] = provider
	}
	if environment != "" {
		params["environment"] = environment
	}
	if resourceService != "" {
		params["resource_service"] = resourceService
	}
	if resourceCategory != "" {
		params["resource_category"] = resourceCategory
	}
	if neo4jScoped {
		bindInfraNeo4jScopeParams(params, access)
	} else {
		access.GraphParams(params)
	}

	var rows []map[string]any
	var broadCapped bool
	var err error
	if isArgoCDCategoryOnly(query, kind, category, provider, environment, resourceService, resourceCategory) {
		rows, err = h.searchArgoCDCategoryRowsWithOffset(r.Context(), access, req.Limit+1, req.Offset)
	} else {
		searchKeyRequest := fulltext.Request{
			Neo4j:       h.GraphBackend == querycontract.GraphBackendNeo4j,
			Query:       query,
			Labels:      labels,
			WhereExtra:  whereExtra,
			Scoped:      neo4jScoped,
			ReturnExprs: infraSearchReturnExprs(),
			Legacy:      cypher,
			Params:      params,
			Offset:      req.Offset,
		}
		if neo4jScoped {
			searchKeyRequest.ScopePredicate = infraResourceScopeListPredicate("n")
		}
		rows, broadCapped, err = h.SearchKey.RowsBounded(r.Context(), h.Neo4j, searchKeyRequest)
	}
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.deployment_chain", infraResourceSearchFailedMessage)
		return
	}

	results := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if len(results) >= req.Limit {
			break
		}
		labels := StringSliceVal(row, "labels")
		result := map[string]any{
			"id":          StringVal(row, "id"),
			"name":        StringVal(row, "name"),
			"labels":      labels,
			"kind":        StringVal(row, "kind"),
			"provider":    infraSearchProviderFromRow(row, labels),
			"environment": StringVal(row, "environment"),
			"source":      StringVal(row, "source"),
			"config_path": StringVal(row, "config_path"),
		}
		if resourceType := StringVal(row, "resource_type"); resourceType != "" {
			result["resource_type"] = resourceType
		}
		if resourceService := StringVal(row, "resource_service"); resourceService != "" {
			result["resource_service"] = resourceService
		}
		if resourceCategory := StringVal(row, "resource_category"); resourceCategory != "" {
			result["resource_category"] = resourceCategory
		}
		if resourceID := StringVal(row, "resource_id"); resourceID != "" {
			result["resource_id"] = resourceID
		}
		if arn := StringVal(row, "arn"); arn != "" {
			result["arn"] = arn
		}
		if accountID := StringVal(row, "account_id"); accountID != "" {
			result["account_id"] = accountID
		}
		if region := StringVal(row, "region"); region != "" {
			result["region"] = region
		}
		if serviceKind := StringVal(row, "service_kind"); serviceKind != "" {
			result["service_kind"] = serviceKind
		}
		if runningImageRef := StringVal(row, "running_image_ref"); runningImageRef != "" {
			result["running_image_ref"] = runningImageRef
		}
		if runningImageDigest := StringVal(row, "running_image_digest"); runningImageDigest != "" {
			result["running_image_digest"] = runningImageDigest
		}
		results = append(results, result)
	}

	WriteSuccess(
		w,
		r,
		http.StatusOK,
		buildInfraSearchResponse(results, req.Limit, req.Offset, len(rows) > req.Limit || broadCapped),
		BuildTruthEnvelope(h.profile(), "platform_impact.deployment_chain", TruthBasisHybrid, "resolved from infrastructure graph search"),
	)
}
