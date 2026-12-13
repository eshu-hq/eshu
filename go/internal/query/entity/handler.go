// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/graph/rows"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	"github.com/eshu-hq/eshu/go/internal/query/infra/fulltext"
	"github.com/eshu-hq/eshu/go/internal/query/kubernetes"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/entity"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/taxonomy"
	"github.com/eshu-hq/eshu/go/internal/query/selector"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/query/supply/readmodel"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Handler exposes HTTP routes for entity queries.
type Handler struct {
	// GraphBackend selects the entity-context anchor dialect (#7380). Only
	// querycontract.GraphBackendNeo4j selects the single indexed CALL () anchor;
	// the zero value and NornicDB keep the per-label loop, because a label
	// disjunction or a many-branch UNION is unreliable on NornicDB (#7006).
	GraphBackend             querycontract.GraphBackend
	Neo4j                    querycontract.GraphQuery
	Content                  querycontract.ContentStore
	CICDRunCorrelations      querycontract.CICDRunCorrelationStore
	ContainerImageIdentities supplychain.ContainerImageIdentityStore
	SBOMAttachments          supplychain.SBOMAttestationAttachmentStore
	Profile                  querycontract.QueryProfile
	Logger                   *slog.Logger
	// Instruments backs operator-facing metrics for degraded-but-successful
	// entity-context reads, e.g. QueryK8sSelectCandidateScanTruncated. Nil is
	// tolerated (metric emission is skipped) so tests can construct
	// Handler without wiring the full telemetry stack.
	Instruments *telemetry.Instruments
	// ContentRelationships builds an entity's content-derived relationships
	// for the GET /api/v0/entities/{entity_id}/context content fallback
	// (getEntityContextFromContent, context_content.go). It is
	// interface-typed rather than a concrete type or func value because
	// assertRouterFieldsWired (cmd/api, cmd/mcp-server wiring completeness
	// tests) only inspects reflect.Interface-kind fields; a nil value here
	// is refused with a 503 rather than silently returning empty
	// relationship lists (#6060).
	ContentRelationships querycontract.ContentRelationshipBuilder
	// InfraSearchKey optionally enables bounded infra_search_key_ft full-text
	// fallback for CloudResource resolution on Neo4j after indexed exact and
	// prefix seeks yield fewer than limit+1 rows (#12315). Nil or a disabled
	// reader (the default when ESHU_INFRA_SEARCH_KEY_READ is unset) keeps
	// default entity-resolution Cypher free of CALL tokens.
	InfraSearchKey *fulltext.Reader
	// LiveKubernetes attaches the bounded live Kubernetes objects the
	// service's repository deploys to get_service_story as live_kubernetes.
	// The zero value attaches nothing.
	LiveKubernetes kubernetes.LiveEnricher
	// Observability attaches bounded dashboards, alert rules, firing counts,
	// and OBSERVED_CALLS to get_service_story as observability. The zero value
	// attaches nothing.
	Observability obsassets.ObservabilityEnricher
	// IncidentFleet attaches bounded PagerDuty services, escalation policies,
	// current on-call schedules, and recent incidents to get_service_story as
	// incidents. The zero value attaches nothing.
	IncidentFleet incident.FleetEnricher
	// SupplyChainPosture attaches bounded Dependabot, code scanning,
	// metadata-only secret scanning, KEV/reachable CVE impact, and SBOM
	// package summaries to get_service_story. The zero value attaches nothing.
	SupplyChainPosture supplyreadmodel.PostureEnricher
}

// errContentRelationshipBuilderNotConfigured is returned when the entity
// context content fallback runs without a ContentRelationships builder. It
// mirrors the code family's sentinel: the route answers 503 so a missing
// wire-in fails loudly instead of silently returning empty relationships.
var errContentRelationshipBuilderNotConfigured = errors.New("content relationship builder not configured")

// Mount registers all entity routes on the given mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/entities/resolve", h.ResolveEntity)
	mux.HandleFunc("GET /api/v0/entities/{entity_id}/context", h.GetEntityContext)
	mux.HandleFunc("GET /api/v0/workloads/{workload_id}/context", h.GetWorkloadContext)
	mux.HandleFunc("GET /api/v0/workloads/{workload_id}/story", h.GetWorkloadStory)
	mux.HandleFunc("GET /api/v0/services/{service_name}/context", h.GetServiceContext)
	mux.HandleFunc("GET /api/v0/services/{service_name}/story", h.GetServiceStory)
	mux.HandleFunc("GET /api/v0/services/{service_name}/api-surface/endpoints", h.GetServiceAPISurfaceEndpoints)
	mux.HandleFunc("GET /api/v0/services/{service_name}/downstream-consumers", h.GetServiceDownstreamConsumers)
	mux.HandleFunc("GET /api/v0/investigations/services/{service_name}", h.InvestigateService)
}

func (h *Handler) profile() querycontract.QueryProfile {
	if h == nil {
		return querycontract.ProfileProduction
	}
	return querycontract.NormalizeQueryProfile(string(h.Profile))
}

// ResolveRequest is the request body for entity resolution.
type ResolveRequest struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	RepoID string `json:"repo_id"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

const serviceLookupWhereClause = "w.name = $service_name OR w.id = $service_name" // #nosec G101 -- Cypher parameterised query template, not a hardcoded credential

// BuildResolveGraphQuery renders the repository-anchored entity
// resolution Cypher for req, or ("", nil) when req carries no RepoID: global
// resolution never touches the graph. Exported for the staying queryplan
// production-binding tests that pin builder bytes; see #6060.
//
// access is accepted but unused: the function returns before it would ever
// matter. It used to also render a global (non-repository-anchored) query
// with a scoped grant, but that whole path -- guarded by
// `!repositoryAnchored`, which is unreachable past the early return two lines
// below -- was dead code (#6786 review follow-up), including the last
// tab-indented `AND EXISTS {...}` block in this file: the same
// newline/tab-before-AND shape that made NornicDB v1.3.3 drop a live WHERE
// clause elsewhere in this file, just never executed here. Removed rather
// than left as inert bait for a future edit to "fix" the early return and
// revive it.
func BuildResolveGraphQuery(
	req ResolveRequest,
	limit int,
	access querycontract.RepositoryAccessFilter,
) (string, map[string]any) {
	if req.RepoID == "" {
		return "", nil
	}
	cypher := `MATCH (r:Repository {id: $repo_id})-[:REPO_CONTAINS]->(f:File)-[:CONTAINS]->(e) WHERE e.name = $name`
	params := map[string]any{"name": req.Name, "repo_id": req.RepoID}

	if req.Type != "" {
		graphLabel, semanticKey, semanticValue, ok := resolveGraphEntityType(req.Type)
		if ok {
			cypher += " AND $type IN labels(e)"
			params["type"] = graphLabel
			if semanticKey != "" {
				cypher += fmt.Sprintf(" AND coalesce(e.%s, '') = $semantic_filter", semanticKey)
				params["semantic_filter"] = semanticValue
			}
		}
	}

	cypher += `
		RETURN e.id as id, labels(e) as labels, e.name as name,
		       f.relative_path as file_path,
		       r.id as repo_id, r.name as repo_name,
		       coalesce(e.language, f.language) as language,
		       e.start_line as start_line,
		       e.end_line as end_line,
` + rows.GraphSemanticMetadataProjection() + `
		ORDER BY e.name
		LIMIT $limit
	`
	params["limit"] = limit + 1
	return cypher, params
}

// ResolveEntity resolves an entity by name and optional type/repo filters. Exported so the staying root resolve tests keep driving the handler; see #6060.
func (h *Handler) ResolveEntity(w http.ResponseWriter, r *http.Request) {
	var req ResolveRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		querycontract.WriteError(w, http.StatusBadRequest, "name is required")
		return
	}
	req.Type = strings.ToLower(strings.TrimSpace(req.Type))
	canonicalContentHandle := strings.HasPrefix(strings.TrimSpace(req.Name), contentEntityIDPrefix)
	if req.Type != "" && !knownResolveEntityType(req.Type) {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("unknown entity type %q", req.Type))
		return
	}
	if req.RepoID == "" {
		if req.Type == "" && !canonicalContentHandle {
			// Omit-type triggers the name-first fan-out (#10659): one exact
			// name resolves across repository, workload, package,
			// cloud_resource, and content entity indexes. A sub-3-character
			// name is refused instead of probing five indexes.
			if len([]rune(req.Name)) < resolveNameFirstMinNameLength {
				querycontract.WriteError(w, http.StatusBadRequest, "name-first lookup requires a name of at least 3 characters")
				return
			}
		} else if _, graphOnly := globalGraphOnlyEntityTypes[req.Type]; graphOnly {
			querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("global entity type %q requires repo_id", req.Type))
			return
		}
	}
	if !acceptResolveEntityOffset(w, req.Offset) {
		return
	}
	limit := NormalizeResolveEntityLimit(req.Limit)
	fetchLimit := resolveEntityFetchWindow(req.Offset, limit)
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if req.RepoID != "" {
		resolvedRepoID, ok := selector.ResolveForRequestWithAccess(w, r, h.Neo4j, h.Content, req.RepoID, access, "code_search.fuzzy_symbol")
		if !ok {
			return
		}
		req.RepoID = resolvedRepoID
	}
	if access.Empty() {
		truth := h.resolveEmptyGrantTruth(req.RepoID, req.Type)
		querycontract.WriteSuccess(w, r, http.StatusOK, resolvedEntityResponse([]map[string]any{}, limit, req.Offset, false), truth)
		return
	}
	if h.writeCanonicalContentEntityResolution(w, r, req, limit) {
		return
	}
	if h.writeWorkloadEntityResolution(w, r, req, limit) {
		return
	}
	if h.writeCloudResourceEntityResolution(w, r, req, limit) {
		return
	}
	if req.RepoID == "" {
		if req.Type == "" {
			if canonicalContentHandle {
				// The canonical path above already answered when the
				// content store is wired; without it the historical
				// 400 stands.
				querycontract.WriteError(w, http.StatusBadRequest, "global entity resolution requires type or repo_id")
				return
			}
			h.writeNameFirstEntityResolution(w, r, req, limit)
			return
		}
		entities, err := h.resolveGlobalContentEntities(r.Context(), req.Name, req.Type, fetchLimit+1)
		if err != nil {
			if querycontract.WriteGraphReadError(w, r, err, "code_search.exact_symbol") {
				return
			}
			if unavailableSentinel(r.Context(), err, entity.ErrEntityNameSearchUnavailable) {
				querycontract.WriteError(w, http.StatusServiceUnavailable, entity.ErrEntityNameSearchUnavailable.Error())
				return
			}
			if unavailableSentinel(r.Context(), err, querycontract.ErrContentSubstringIndexesNotReady) {
				querycontract.WriteError(w, http.StatusServiceUnavailable, querycontract.ErrContentSubstringIndexesNotReady.Error())
				return
			}
			tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, resolveGlobalContentEntitiesFailedMessage)
			return
		}
		entities, truncated := sliceResolvedEntityPage(normalizeResolvedEntities(entities, fetchLimit+1), limit, req.Offset)
		querycontract.WriteSuccess(w, r, http.StatusOK, resolvedEntityResponse(entities, limit, req.Offset, truncated), globalContentEntityResolveTruthEnvelope(h.profile()))
		return
	}

	cypher, params := BuildResolveGraphQuery(req, fetchLimit, access)

	var (
		rows []map[string]any
		err  error
	)
	if h.Neo4j != nil {
		rows, err = h.Neo4j.Run(r.Context(), cypher, params)
		if err != nil {
			writeReadFailure(w, r, err, "code_search.fuzzy_symbol", resolveEntityQueryFailedMessage)
			return
		}
	}

	entities := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		entity := map[string]any{
			"id":         querycontract.StringVal(row, "id"),
			"labels":     querycontract.StringSliceVal(row, "labels"),
			"name":       querycontract.StringVal(row, "name"),
			"file_path":  querycontract.StringVal(row, "file_path"),
			"repo_id":    querycontract.StringVal(row, "repo_id"),
			"repo_name":  querycontract.StringVal(row, "repo_name"),
			"language":   querycontract.StringVal(row, "language"),
			"start_line": querycontract.IntVal(row, "start_line"),
			"end_line":   querycontract.IntVal(row, "end_line"),
		}
		if metadata := taxonomy.GraphResultMetadata(row); len(metadata) > 0 {
			entity["metadata"] = metadata
		}
		entities = append(entities, entity)
	}
	// Rank and slice before enrichment: every row of a repo-anchored window
	// carries the anchored repo_id and its graph labels, id, and file_path,
	// which are all normalizeResolvedEntities ranks on, so enriching only the
	// returned page (<= 100 rows) keeps the exact-key lookup inside
	// MaxEntityContentKeys at any valid offset.
	entities = normalizeResolvedEntities(entities, fetchLimit+1)
	// The content fallback answers when the graph window holds no rows at
	// all, on every page, so a page past the first keeps reading the same
	// backend that answered page one.
	graphEmpty := len(entities) == 0
	entities, truncated := sliceResolvedEntityPage(entities, limit, req.Offset)
	entities, err = h.EnrichEntityResultsWithContentMetadata(r.Context(), entities, req.RepoID, req.Name, len(entities))
	if err != nil {
		writeReadFailure(w, r, err, "code_search.fuzzy_symbol", resolveEntityEnrichmentFailedMessage)
		return
	}
	for i := range entities {
		attachSemanticSummary(entities[i])
	}
	if _, err := hydrateResolvedEntityRepoIdentity(r.Context(), h.Neo4j, h.Content, entities); err != nil {
		writeReadFailure(w, r, err, "code_search.fuzzy_symbol", resolveEntityRepoIdentityFailedMessage)
		return
	}
	if graphEmpty {
		entities, err = h.resolveEntityFromContent(r.Context(), req.Name, req.Type, req.RepoID, fetchLimit+1)
		if err != nil {
			writeReadFailure(w, r, err, "code_search.fuzzy_symbol", resolveEntityContentFallbackFailedMessage)
			return
		}
		entities, truncated = sliceResolvedEntityPage(entities, limit, req.Offset)
	}

	querycontract.WriteSuccess(w, r, http.StatusOK, resolvedEntityResponse(entities, limit, req.Offset, truncated), resolveTruthEnvelope(h.profile()))
}

func (h *Handler) resolveEmptyGrantTruth(repoID, entityType string) *querycontract.TruthEnvelope {
	truth := resolveTruthEnvelope(h.profile())
	if repoID == "" {
		truth = globalContentEntityResolveTruthEnvelope(h.profile())
	}
	if strings.EqualFold(strings.TrimSpace(entityType), "workload") {
		truth = workloadEntityResolveTruthEnvelope(h.profile())
	}
	if strings.EqualFold(strings.TrimSpace(entityType), "cloud_resource") {
		truth = cloudResourceEntityResolveTruthEnvelope(h.profile())
	}
	return truth
}
