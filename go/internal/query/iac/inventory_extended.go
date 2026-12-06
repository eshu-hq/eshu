// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const stateResourceInventorySearchSQL = `
WITH active_state_resources AS (
  SELECT fact.scope_id,
         fact.generation_id,
         COALESCE(snap.lineage, '') AS lineage,
         COALESCE(fact.payload->>'address', '') AS address,
         COALESCE(fact.payload->>'resource_type', '') AS item_type,
         COALESCE(fact.payload->>'provider', '') AS provider,
         COALESCE(fact.payload->>'module', '') AS module_raw,
         COALESCE(fact.payload->>'config_repo_id', fact.payload->>'repo_id', '') AS repo_id,
         CASE
           WHEN COALESCE(fact.payload->>'address', '') LIKE 'module."%'
             THEN split_part(fact.payload->>'address', '"', 2)
           WHEN COALESCE(fact.payload->>'address', '') LIKE 'module.%'
             THEN split_part(split_part(substr(fact.payload->>'address', 8), '.', 1), '[', 1)
           ELSE COALESCE(fact.payload->>'module', '')
         END AS module_name,
         generation.ingested_at,
         fact.fact_id
  FROM scope_generations AS generation
  JOIN fact_records AS fact
    ON fact.scope_id = generation.scope_id
   AND fact.generation_id = generation.generation_id
  LEFT JOIN LATERAL (
    SELECT COALESCE(sf.payload->>'lineage', '') AS lineage
    FROM fact_records AS sf
    WHERE sf.scope_id = fact.scope_id
      AND sf.generation_id = fact.generation_id
      AND sf.fact_kind = 'terraform_state_snapshot'
      AND sf.is_tombstone = FALSE
    ORDER BY sf.observed_at DESC, sf.fact_id DESC
    LIMIT 1
  ) AS snap ON TRUE
  WHERE generation.status = 'active'
    AND fact.fact_kind = 'terraform_state_resource'
    AND fact.is_tombstone = FALSE
    AND COALESCE(fact.payload->>'address', '') <> ''
    AND (
      NOT $1::boolean
      OR COALESCE(fact.payload->>'config_repo_id', fact.payload->>'repo_id', '') = ANY($2::text[])
      OR fact.scope_id = ANY($3::text[])
    )
)
SELECT scope_id, generation_id, lineage, address
FROM active_state_resources
WHERE (
    $5::text = ''
    OR strpos(lower(address), lower($5)) > 0
    OR strpos(lower(item_type), lower($5)) > 0
    OR strpos(lower(provider), lower($5)) > 0
    OR strpos(lower(module_name), lower($5)) > 0
    OR strpos(lower(repo_id), lower($5)) > 0
    OR strpos(lower('TerraformStateResource'), lower($5)) > 0
    OR strpos(lower($4), lower($5)) > 0
  )
  AND ($6::text = '' OR item_type = $6)
  AND ($7::text = '' OR provider = $7)
  AND ($8::text = '' OR module_name = $8 OR module_raw = $8)
  AND ($9::text = '' OR repo_id = $9)
  AND ($10::text = '' OR address >= $10)
ORDER BY address, scope_id, fact_id
LIMIT $11`

const moduleMetadataLookupSQL = `
SELECT COALESCE(fact.payload->>'repo_id', '') AS repo_id,
       COALESCE(fact.payload->>'relative_path', '') AS relative_path,
       fact.payload->'parsed_file_data'->'terraform_modules' AS terraform_modules
FROM scope_generations AS generation
JOIN fact_records AS fact
  ON fact.scope_id = generation.scope_id
 AND fact.generation_id = generation.generation_id
WHERE generation.status = 'active'
  AND fact.fact_kind = 'file'
  AND fact.is_tombstone = FALSE
  AND jsonb_typeof(fact.payload->'parsed_file_data'->'terraform_modules') = 'array'
  AND jsonb_array_length(fact.payload->'parsed_file_data'->'terraform_modules') > 0
  AND (
    NOT $1::boolean
    OR fact.payload->>'repo_id' = ANY($2::text[])
    OR fact.scope_id = ANY($3::text[])
  )
  AND fact.payload->>'repo_id' = ANY($4::text[])
  AND fact.payload->>'relative_path' = ANY($5::text[])
ORDER BY generation.ingested_at DESC, fact.fact_id DESC`

// searchStateResources selects active terraform_state_resource candidates from
// Postgres, derives each node's canonical TerraformStateResource uid, and
// applies deterministic (name, id) keyset pagination.
func (s PostgresIaCInventoryStore) searchStateResources(
	ctx context.Context,
	search InventorySearch,
	access querycontract.RepositoryAccessFilter,
) ([]InventoryCandidate, error) {
	afterName := strings.TrimSpace(search.AfterName)
	afterID := strings.TrimSpace(search.AfterID)
	fetchLimit := search.Limit
	if afterName != "" {
		// Fetch extra headroom when resuming mid-address so same-address ties
		// across distinct state scopes do not starve the requested page.
		fetchLimit = search.Limit + 64
	}
	rows, err := s.db.QueryContext(
		ctx,
		stateResourceInventorySearchSQL,
		access.Scoped(),
		access.GrantedRepositoryIDs(),
		access.GrantedScopeIDs(),
		string(search.Kind),
		strings.TrimSpace(search.Query),
		strings.TrimSpace(search.Type),
		strings.TrimSpace(search.Provider),
		strings.TrimSpace(search.Module),
		strings.TrimSpace(search.Repository),
		afterName,
		fetchLimit,
	)
	if err != nil {
		return nil, fmt.Errorf("search active terraform state resources: %w", err)
	}
	defer func() { _ = rows.Close() }()

	seen := map[string]struct{}{}
	candidates := make([]InventoryCandidate, 0, search.Limit)
	for rows.Next() {
		var scopeID, generationID, lineage, address string
		if err := rows.Scan(&scopeID, &generationID, &lineage, &address); err != nil {
			return nil, fmt.Errorf("scan active terraform state resource candidate: %w", err)
		}
		uid := terraformStateResourceUID(scopeID, lineage, address)
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		candidates = append(candidates, InventoryCandidate{
			ID:           uid,
			Name:         address,
			GenerationID: generationID,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search active terraform state resources: %w", err)
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Name != candidates[j].Name {
			return candidates[i].Name < candidates[j].Name
		}
		return candidates[i].ID < candidates[j].ID
	})

	if afterName != "" || afterID != "" {
		filtered := candidates[:0]
		for _, candidate := range candidates {
			if candidate.Name > afterName || (candidate.Name == afterName && candidate.ID > afterID) {
				filtered = append(filtered, candidate)
			}
		}
		candidates = filtered
	}
	if len(candidates) > search.Limit {
		candidates = candidates[:search.Limit]
	}
	return candidates, nil
}

func terraformStateResourceUID(scopeID, lineage, address string) string {
	return facts.StableID("TerraformStateCanonicalNode", map[string]any{
		"kind":    "resource",
		"scope":   strings.TrimSpace(scopeID),
		"lineage": strings.TrimSpace(lineage),
		"key":     strings.TrimSpace(address),
	})
}

// LookupModuleMetadata reads active file facts' parsed_file_data.terraform_modules
// arrays for the supplied module keys so kind=module surfaces source and version
// even though content_entity metadata strips the reserved "source" key.
func (s PostgresIaCInventoryStore) LookupModuleMetadata(
	ctx context.Context,
	keys []ModuleMetadataKey,
	access querycontract.RepositoryAccessFilter,
) (map[ModuleMetadataKey]ModuleMetadata, error) {
	if s.db == nil || len(keys) == 0 {
		return nil, nil
	}
	repoSet := map[string]struct{}{}
	pathSet := map[string]struct{}{}
	for _, key := range keys {
		if r := strings.TrimSpace(key.RepoID); r != "" {
			repoSet[r] = struct{}{}
		}
		if p := strings.TrimSpace(key.RelativePath); p != "" {
			pathSet[p] = struct{}{}
		}
	}
	if len(repoSet) == 0 || len(pathSet) == 0 {
		return nil, nil
	}
	repos := make([]string, 0, len(repoSet))
	for r := range repoSet {
		repos = append(repos, r)
	}
	paths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		paths = append(paths, p)
	}
	sort.Strings(repos)
	sort.Strings(paths)

	rows, err := s.db.QueryContext(
		ctx,
		moduleMetadataLookupSQL,
		access.Scoped(),
		access.GrantedRepositoryIDs(),
		access.GrantedScopeIDs(),
		repos,
		paths,
	)
	if err != nil {
		return nil, fmt.Errorf("lookup terraform module metadata: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make(map[ModuleMetadataKey]ModuleMetadata, len(keys))
	for rows.Next() {
		var repoID, relPath string
		var rawModules []byte
		if err := rows.Scan(&repoID, &relPath, &rawModules); err != nil {
			return nil, fmt.Errorf("scan terraform module metadata: %w", err)
		}
		var entries []map[string]any
		if err := json.Unmarshal(rawModules, &entries); err != nil {
			continue
		}
		for _, entry := range entries {
			name := querycontract.StringVal(entry, "name")
			if name == "" {
				continue
			}
			meta := ModuleMetadata{
				Source:  querycontract.StringVal(entry, "source"),
				Version: querycontract.StringVal(entry, "version"),
			}
			if meta.Source == "" && meta.Version == "" {
				continue
			}
			exactKey := ModuleMetadataKey{
				RepoID:       repoID,
				RelativePath: relPath,
				Name:         name,
				LineNumber:   querycontract.IntVal(entry, "line_number"),
			}
			if _, exists := out[exactKey]; !exists {
				out[exactKey] = meta
			}
			fallbackKey := ModuleMetadataKey{
				RepoID:       repoID,
				RelativePath: relPath,
				Name:         name,
			}
			if _, exists := out[fallbackKey]; !exists {
				out[fallbackKey] = meta
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("lookup terraform module metadata: %w", err)
	}
	return out, nil
}

func hydrateModuleMetadata(
	ctx context.Context,
	store InventoryStore,
	results []resourceRow,
	access querycontract.RepositoryAccessFilter,
) error {
	lookup, ok := store.(ModuleMetadataStore)
	if !ok {
		return nil
	}
	var keys []ModuleMetadataKey
	for _, row := range results {
		if row.Source != "" && row.Version != "" {
			continue
		}
		if row.RepoID == "" || row.RelativePath == "" || row.Name == "" {
			continue
		}
		keys = append(keys, ModuleMetadataKey{
			RepoID:       row.RepoID,
			RelativePath: row.RelativePath,
			Name:         row.Name,
			LineNumber:   row.LineNumber,
		})
	}
	if len(keys) == 0 {
		return nil
	}
	metaByKey, err := lookup.LookupModuleMetadata(ctx, keys, access)
	if err != nil {
		return err
	}
	for i := range results {
		if results[i].Source != "" && results[i].Version != "" {
			continue
		}
		exactKey := ModuleMetadataKey{
			RepoID:       results[i].RepoID,
			RelativePath: results[i].RelativePath,
			Name:         results[i].Name,
			LineNumber:   results[i].LineNumber,
		}
		meta, found := metaByKey[exactKey]
		if !found {
			meta, found = metaByKey[ModuleMetadataKey{
				RepoID:       results[i].RepoID,
				RelativePath: results[i].RelativePath,
				Name:         results[i].Name,
			}]
		}
		if !found {
			continue
		}
		if results[i].Source == "" {
			results[i].Source = meta.Source
		}
		if results[i].Version == "" {
			results[i].Version = meta.Version
		}
	}
	return nil
}
