// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// content_types.go holds the entity type vocabularies and the
// content-store entity lookup helpers extracted from handler.go to keep that
// file under the 500-line cap.

package entity

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/taxonomy"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/entity"
)

const contentEntityIDPrefix = "content-entity:"

var resolverOnlyGraphEntityTypes = map[string]string{
	"workload":       "Workload",
	"cloud_resource": "CloudResource",
}

// graphResolvableNotLanguageQueryableEntityTypes maps entity types that
// resolve_entity filters by graph label but that are deliberately excluded from
// the language-query entity_type enum: their entities carry language "yaml",
// which supportedLanguages does not accept, so no language/entity_type pair
// could ever return rows. They are NOT in resolverOnlyGraphEntityTypes because
// these types ARE content-backed — that map's resolveEntityFromContent
// short-circuit would break their content fallback. Keep each entry paired with
// a resolveContentBackedEntityTypes entry (content_types_atlantis_test.go).
var graphResolvableNotLanguageQueryableEntityTypes = map[string]string{
	"atlantis_project":  "AtlantisProject",
	"atlantis_workflow": "AtlantisWorkflow",
}

var globalGraphOnlyEntityTypes = map[string]struct{}{
	"repository": {},
	"directory":  {},
	"file":       {},
}

// EntityContextAnchorLabelDisjunction is the fast-path label set
// GetEntityContext tries, one label per MATCH, before its unlabeled fallback
// (issue #7006). This per-label loop runs on NornicDB; on Neo4j the
// schema-closed indexed anchor seeks every uid- or id-constrained schema
// label instead (#7212, see neo4jAnchorRankOrder) and no unlabeled fallback
// follows it.
//
// It covers every label resolve_entity can return with no content-store
// fallback row -- querycontract.GraphBackedEntityTypes (Repository,
// Directory, File, Module, Function, Class, Struct, Enum, Union, Macro,
// TypeAnnotation) plus Workload (resolverOnlyGraphEntityTypes above) -- and
// the other common id-indexed labels a caller holds ids for: Interface and
// TypeAlias from call-chain responses, WorkloadInstance from workload
// context. It is a latency list, not a completeness list: the pre-#7006
// `MATCH (e) WHERE e.id = $entity_id` matched an id on any label, so on
// NornicDB GetEntityContext finishes with that unlabeled read when every
// label here misses, and an id on any other label still resolves there. On
// Neo4j an id outside the schema-closed anchor answers not-found; the
// id-anchor census counts such nodes as unreachable.
//
// This is kept as a "|"-joined string (rather than only the slice below) so
// TestEntityContextAnchorLabelDisjunctionCoversEveryGraphOnlyResolveEntityType
// can assert set membership independent of iteration order. It must NOT be
// interpolated directly into a Cypher label position: on the pinned
// NornicDB build a label DISJUNCTION in one MATCH (`MATCH (n:A|B)`, with
// either a trailing WHERE or an inline property map) silently matches zero
// rows for an id a single-label MATCH resolves correctly -- live-proven on
// QA for both a code-entity and an infra-entity id (issue #7006). Use
// EntityContextAnchorLabels to iterate one label per MATCH instead.
const EntityContextAnchorLabelDisjunction = "Repository|Directory|File|Module|Function|Class|Struct|Enum|Union|Macro|TypeAnnotation|Workload|WorkloadInstance|CloudResource|Interface|TypeAlias"

// EntityContextAnchorLabels is EntityContextAnchorLabelDisjunction's labels,
// ordered most-common-first (the six code-entity labels
// codequery/chain.AnchorLabelDisjunction already prioritizes, then the rarer
// structural/infra types) so GetEntityContext's per-label anchor loop
// resolves the common case on its first try. The loop runs on NornicDB. On
// Neo4j the list sets only the rank of its constrained labels: the indexed
// anchor seeks every uid- or id-constrained schema label (#7212, see
// neo4jAnchorRankOrder).
var EntityContextAnchorLabels = []string{
	"Function", "Class", "Struct", "Interface", "TypeAlias", "File",
	"Repository", "Directory", "Module", "Enum", "Union", "Macro", "TypeAnnotation", "Workload",
	"WorkloadInstance", "CloudResource",
}

func knownResolveEntityType(typeName string) bool {
	if _, ok := globalGraphOnlyEntityTypes[typeName]; ok {
		return true
	}
	if _, ok := resolverOnlyGraphEntityTypes[typeName]; ok {
		return true
	}
	_, ok := globalContentEntityType(typeName)
	return ok
}

// GlobalContentEntityFilter is the content-index name filter for one global entity type. Exported for the staying name-search test; see #6060.
type GlobalContentEntityFilter struct {
	EntityType    string
	MetadataKey   string
	MetadataValue string
}

func globalContentEntityType(typeName string) (string, bool) {
	filter, ok := GlobalContentEntityNameFilter(typeName)
	return filter.EntityType, ok
}

// GlobalContentEntityNameFilter maps a global entity type name to its content-index filter. Exported for the staying name-search test; see #6060.
func GlobalContentEntityNameFilter(typeName string) (GlobalContentEntityFilter, bool) {
	if _, graphOnly := globalGraphOnlyEntityTypes[typeName]; graphOnly {
		return GlobalContentEntityFilter{}, false
	}
	if semanticType, ok := taxonomy.ElixirSemanticEntityTypes[typeName]; ok {
		return GlobalContentEntityFilter{
			EntityType: semanticType.BaseType, MetadataKey: semanticType.MetadataKey, MetadataValue: semanticType.MetadataValue,
		}, true
	}
	if entityType, ok := resolveContentBackedEntityTypes[typeName]; ok {
		return GlobalContentEntityFilter{EntityType: entityType}, true
	}
	if entityType, ok := taxonomy.ContentBackedEntityTypes[typeName]; ok {
		return GlobalContentEntityFilter{EntityType: entityType}, true
	}
	if entityType, ok := taxonomy.GraphBackedEntityTypes[typeName]; ok {
		return GlobalContentEntityFilter{EntityType: entityType}, true
	}
	if entityType, ok := taxonomy.GraphFirstContentBackedEntityTypes[typeName]; ok {
		return GlobalContentEntityFilter{EntityType: entityType}, true
	}
	return GlobalContentEntityFilter{}, false
}

func (h *Handler) resolveGlobalContentEntities(ctx context.Context, name, typeName string, limit int) ([]map[string]any, error) {
	searcher, ok := h.Content.(entity.EntityNameSearcher)
	if !ok {
		return nil, entity.ErrEntityNameSearchUnavailable
	}
	filter, ok := GlobalContentEntityNameFilter(typeName)
	if !ok {
		return nil, fmt.Errorf("unsupported global entity type %q", typeName)
	}
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	search := entity.EntityNameSearch{
		Name: name, Match: entity.EntityNameMatchExact, Scope: entity.EntityNameScopeAll,
		EntityType: filter.EntityType, MetadataKey: filter.MetadataKey, MetadataValue: filter.MetadataValue, Limit: limit,
	}
	if access.Scoped() {
		search.Scope = entity.EntityNameScopeRepositories
		search.RepositoryIDs = access.RepositorySearchIDs()
	}
	rows, err := searcher.SearchEntityNames(ctx, search)
	if err != nil {
		return nil, err
	}
	results := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		results = append(results, contentEntityToMap(row))
	}
	return results, nil
}

func (h *Handler) writeCanonicalContentEntityResolution(
	w http.ResponseWriter,
	r *http.Request,
	req ResolveRequest,
	limit int,
) bool {
	entities, handled, err := h.resolveCanonicalContentEntityID(
		r.Context(),
		req.Name,
		req.Type,
		req.RepoID,
	)
	if err != nil {
		writeReadFailure(w, r, err, "code_search.exact_symbol", resolveCanonicalContentEntityFailedMessage)
		return true
	}
	if !handled {
		return false
	}
	graphHydrated, err := hydrateResolvedEntityRepoIdentity(r.Context(), h.Neo4j, h.Content, entities)
	if err != nil {
		writeReadFailure(w, r, err, "code_search.exact_symbol", resolveCanonicalRepoIdentityFailedMessage)
		return true
	}
	entities = normalizeResolvedEntities(entities, resolveEntityFetchWindow(req.Offset, limit)+1)
	entities, truncated := sliceResolvedEntityPage(entities, limit, req.Offset)
	if entities == nil {
		entities = []map[string]any{}
	}
	querycontract.WriteSuccess(
		w,
		r,
		http.StatusOK,
		resolvedEntityResponse(entities, limit, req.Offset, truncated),
		canonicalContentEntityResolveTruthEnvelope(h.profile(), graphHydrated),
	)
	return true
}

func (h *Handler) resolveCanonicalContentEntityID(
	ctx context.Context,
	name string,
	typeName string,
	repoID string,
) ([]map[string]any, bool, error) {
	entityID := strings.TrimSpace(name)
	if h == nil || h.Content == nil || !strings.HasPrefix(entityID, contentEntityIDPrefix) {
		return nil, false, nil
	}
	entity, err := h.Content.GetEntityContent(ctx, entityID)
	if err != nil {
		return nil, true, err
	}
	if entity == nil {
		return []map[string]any{}, true, nil
	}
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() || !access.AllowsRepositoryID(entity.RepoID) {
		return []map[string]any{}, true, nil
	}
	if repoID != "" && entity.RepoID != repoID {
		return []map[string]any{}, true, nil
	}
	wantType := contentEntityTypeForResolve(strings.ToLower(strings.TrimSpace(typeName)))
	if wantType != "" && !strings.EqualFold(entity.EntityType, wantType) {
		return []map[string]any{}, true, nil
	}
	return []map[string]any{contentEntityToMap(*entity)}, true, nil
}

func (h *Handler) resolveEntityFromContent(
	ctx context.Context,
	name string,
	typeName string,
	repoID string,
	limit int,
) ([]map[string]any, error) {
	if _, graphOnly := resolverOnlyGraphEntityTypes[strings.ToLower(strings.TrimSpace(typeName))]; graphOnly {
		return []map[string]any{}, nil
	}
	if h == nil || h.Content == nil || repoID == "" || name == "" {
		if h == nil || h.Content == nil || name == "" {
			return []map[string]any{}, nil
		}
	}

	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() || (repoID != "" && !access.AllowsRepositoryID(repoID)) {
		return []map[string]any{}, nil
	}
	entityType := contentEntityTypeForResolve(typeName)
	var (
		rows []querycontract.EntityContent
		err  error
	)
	if repoID != "" {
		rows, err = h.Content.SearchEntitiesByName(ctx, repoID, entityType, name, limit)
		if err != nil {
			return nil, err
		}
	} else if access.Scoped() {
		for _, allowedRepoID := range access.RepositorySearchIDs() {
			if len(rows) >= limit {
				break
			}
			scopedRows, searchErr := h.Content.SearchEntitiesByName(ctx, allowedRepoID, entityType, name, limit-len(rows))
			if searchErr != nil {
				return nil, searchErr
			}
			rows = append(rows, scopedRows...)
		}
	} else {
		rows, err = h.Content.SearchEntitiesByNameAnyRepo(ctx, entityType, name, limit)
		if err != nil {
			return nil, err
		}
	}

	results := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		results = append(results, contentEntityToMap(row))
	}
	return results, nil
}

// contentEntityTypeForResolve forwards to
// taxonomy.ContentEntityTypeForResolve. The implementation moved to
// querycontract for #6060 and on to querycontract/taxonomy for #6597; this
// wrapper keeps entity callers unchanged.
func contentEntityTypeForResolve(typeName string) string {
	return taxonomy.ContentEntityTypeForResolve(typeName)
}

// ResolveGraphEntityType maps a user-facing entity type to its graph label
// plus semantic key/value. Exported for the staying root live comparison
// test via the root forwarder; the canonical implementation stays
// unexported beside the other content-type maps.
func ResolveGraphEntityType(typeName string) (string, string, string, bool) {
	return resolveGraphEntityType(typeName)
}

func resolveGraphEntityType(typeName string) (string, string, string, bool) {
	if graphLabel, semanticKey, semanticValue, ok := taxonomy.ElixirGraphSemanticEntityType(typeName); ok {
		return graphLabel, semanticKey, semanticValue, true
	}
	if graphLabel, ok := taxonomy.GraphBackedEntityTypes[typeName]; ok {
		return graphLabel, "", "", true
	}
	if graphLabel, ok := resolverOnlyGraphEntityTypes[typeName]; ok {
		return graphLabel, "", "", true
	}
	if graphLabel, ok := taxonomy.GraphFirstContentBackedEntityTypes[typeName]; ok {
		return graphLabel, "", "", true
	}
	if graphLabel, ok := graphResolvableNotLanguageQueryableEntityTypes[typeName]; ok {
		return graphLabel, "", "", true
	}
	return "", "", "", false
}

// resolveContentBackedEntityTypes forwards to
// taxonomy.ResolveContentBackedEntityTypes. The implementation moved to
// querycontract for #6060 and on to querycontract/taxonomy for #6597; this
// alias keeps entity callers unchanged.
var resolveContentBackedEntityTypes = taxonomy.ResolveContentBackedEntityTypes

func contentEntityToMap(entity querycontract.EntityContent) map[string]any {
	result := map[string]any{
		"id":         entity.EntityID,
		"entity_id":  entity.EntityID,
		"name":       entity.EntityName,
		"labels":     []string{entity.EntityType},
		"file_path":  entity.RelativePath,
		"repo_id":    entity.RepoID,
		"repo_name":  entity.RepoName,
		"language":   entity.Language,
		"start_line": entity.StartLine,
		"end_line":   entity.EndLine,
		"metadata":   entity.Metadata,
	}
	attachSemanticSummary(result)
	return result
}
