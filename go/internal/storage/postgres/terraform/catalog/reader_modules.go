// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ListModules returns one bounded page of active module declarations or
// grouped rollups.
func (r *Reader) ListModules(ctx context.Context, filter ModuleFilter) (ModulePage, error) {
	if r == nil || r.queryer == nil {
		return ModulePage{}, fmt.Errorf("terraform catalog reader database is required")
	}
	if emptyScopedGrant(filter.Scoped, filter.AllowedRepoIDs, filter.AllowedScopeIDs) {
		return ModulePage{Rows: []ModuleDeclarationRow{}, Groups: []ModuleGroupRow{}}, nil
	}

	groupBy := strings.TrimSpace(filter.GroupBy)
	if groupBy == "" {
		groupBy = GroupByNone
	}
	switch groupBy {
	case GroupByNone:
		return r.listModulesUngrouped(ctx, filter)
	case GroupBySource:
		return r.listModulesGroupedBySource(ctx, filter)
	case GroupBySourceVersion:
		return r.listModulesGroupedBySourceVersion(ctx, filter)
	case GroupByRepo:
		return r.listModulesGroupedByRepo(ctx, filter)
	default:
		return ModulePage{}, fmt.Errorf("unsupported module group_by %q", groupBy)
	}
}

// CountExcludedModules counts active module declarations matching base filters
// that cannot be placed relative to filter.VersionBounds.
func (r *Reader) CountExcludedModules(ctx context.Context, filter ModuleFilter) (ExcludedSummary, error) {
	summary := ExcludedSummary{BySpecKind: map[string]int{}}
	if len(filter.VersionBounds) == 0 {
		return summary, nil
	}
	if r == nil || r.queryer == nil {
		return ExcludedSummary{}, fmt.Errorf("terraform catalog reader database is required")
	}
	if emptyScopedGrant(filter.Scoped, filter.AllowedRepoIDs, filter.AllowedScopeIDs) {
		return summary, nil
	}

	var b sqlBuilder
	appendModuleBasePredicates(&b, filter)
	b.appendUndecidedVersionPredicate(filter.VersionBounds)

	query := `SELECT d.spec_kind, COUNT(*) AS excluded_count
FROM terraform_module_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
GROUP BY d.spec_kind
ORDER BY d.spec_kind ASC`

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.count_excluded_modules"),
		query,
		b.args...,
	)
	if err != nil {
		return ExcludedSummary{}, fmt.Errorf("count excluded terraform modules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var specKind string
		var count int
		if err := rows.Scan(&specKind, &count); err != nil {
			return ExcludedSummary{}, fmt.Errorf("scan excluded terraform module count: %w", err)
		}
		if count > 0 {
			summary.BySpecKind[specKind] += count
			summary.Total += count
		}
	}
	if err := rows.Err(); err != nil {
		return ExcludedSummary{}, fmt.Errorf("iterate excluded terraform module counts: %w", err)
	}
	return summary, nil
}

// ListModuleConsumerCounts returns distinct active consumer repository counts
// per normalized_source, bounded to normalizedSources and the caller's grant.
func (r *Reader) ListModuleConsumerCounts(
	ctx context.Context,
	normalizedSources []string,
	filter ModuleFilter,
) (map[string]int, error) {
	sources := cleanNonEmpty(normalizedSources)
	if len(sources) == 0 {
		return map[string]int{}, nil
	}
	if r == nil || r.queryer == nil {
		return nil, fmt.Errorf("terraform catalog reader database is required")
	}
	if emptyScopedGrant(filter.Scoped, filter.AllowedRepoIDs, filter.AllowedScopeIDs) {
		return map[string]int{}, nil
	}

	var b sqlBuilder
	b.addCond("d.normalized_source = ANY(" + b.addArg(array.StringArray(sources)) + "::text[])")
	b.addCond(unresolvedModuleInterpolationExclusionSQL)
	b.appendGrantPredicate(filter.Scoped, filter.AllowedRepoIDs, filter.AllowedScopeIDs)

	query := `SELECT d.normalized_source, COUNT(DISTINCT NULLIF(d.repo_id, '')) AS consumer_count
FROM terraform_module_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
GROUP BY d.normalized_source`

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_module_consumer_counts"),
		query,
		b.args...,
	)
	if err != nil {
		return nil, fmt.Errorf("list terraform module consumer counts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[string]int, len(sources))
	for rows.Next() {
		var src string
		var count int
		if err := rows.Scan(&src, &count); err != nil {
			return nil, fmt.Errorf("scan terraform module consumer count: %w", err)
		}
		counts[src] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate terraform module consumer counts: %w", err)
	}
	return counts, nil
}

// ListActiveUsesModuleRelationships loads active USES_MODULE resolved
// relationships for a bounded set of consumer repo_ids, joining active
// relationship_generations.
func (r *Reader) ListActiveUsesModuleRelationships(
	ctx context.Context,
	sourceRepoIDs []string,
) ([]ModuleRelationshipEdge, error) {
	repos := cleanNonEmpty(sourceRepoIDs)
	if len(repos) == 0 {
		return nil, nil
	}
	if r == nil || r.queryer == nil {
		return nil, fmt.Errorf("terraform catalog reader database is required")
	}

	const query = `SELECT rr.source_repo_id, rr.target_repo_id, rr.details
FROM resolved_relationships AS rr
JOIN relationship_generations AS rg
  ON rg.generation_id = rr.generation_id
 AND rg.status = 'active'
WHERE rr.source_repo_id = ANY($1::text[])
  AND rr.relationship_type = 'USES_MODULE'
  AND rr.target_repo_id IS NOT NULL
  AND rr.target_repo_id <> ''
ORDER BY rr.source_repo_id ASC, rr.target_repo_id ASC, rr.resolved_id ASC`

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_uses_module_relationships"),
		query,
		array.StringArray(repos),
	)
	if err != nil {
		return nil, fmt.Errorf("list active USES_MODULE relationships: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var edges []ModuleRelationshipEdge
	for rows.Next() {
		var edge ModuleRelationshipEdge
		if err := rows.Scan(&edge.SourceRepoID, &edge.TargetRepoID, &edge.DetailsJSON); err != nil {
			return nil, fmt.Errorf("scan USES_MODULE relationship: %w", err)
		}
		edges = append(edges, edge)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate USES_MODULE relationships: %w", err)
	}
	return edges, nil
}

// unresolvedModuleInterpolationExclusionSQL excludes module declaration rows
// whose normalized_source still carries raw HCL `${` or template `{{` tokens
// across every ungrouped, grouped, excluded-count, and consumer-count read,
// without dropping valid rows whose normalized_source is clean and whose raw
// source/raw_version carried `?ref=${...}` or interpolated URL userinfo before
// re-projection (#13585, #13678). When `SPLIT_PART(d.source, '?', 1)` still
// contains `${` or `{{` (e.g. `oauth2:${var.token}@...`), projection falls back
// to the clean `d.normalized_source` so credentials never leak.
const (
	unresolvedModuleInterpolationExclusionSQL = "d.normalized_source NOT LIKE '%${%' AND d.normalized_source NOT LIKE '%{{%'"
	sanitizedModuleSourceExprSQL              = "CASE WHEN d.source LIKE '%${%' OR d.source LIKE '%{{%' THEN CASE WHEN SPLIT_PART(d.source, '?', 1) LIKE '%${%' OR SPLIT_PART(d.source, '?', 1) LIKE '%{{%' THEN d.normalized_source ELSE SPLIT_PART(d.source, '?', 1) END ELSE d.source END"
	sanitizedModuleRawVersionExprSQL          = "CASE WHEN d.raw_version LIKE '%${%' OR d.raw_version LIKE '%{{%' THEN '' ELSE d.raw_version END"
)

func appendModuleBasePredicates(b *sqlBuilder, filter ModuleFilter) {
	b.addCond(unresolvedModuleInterpolationExclusionSQL)
	if norm := strings.TrimSpace(filter.Source); norm != "" {
		b.addCond("d.normalized_source = " + b.addArg(norm))
	}
	if kind := strings.TrimSpace(filter.SourceKind); kind != "" {
		b.addCond("d.source_kind = " + b.addArg(kind))
	}
	if repo := strings.TrimSpace(filter.RepoID); repo != "" {
		b.addCond("d.repo_id = " + b.addArg(repo))
	}
	b.appendGrantPredicate(filter.Scoped, filter.AllowedRepoIDs, filter.AllowedScopeIDs)
}

func (r *Reader) listModulesUngrouped(ctx context.Context, filter ModuleFilter) (ModulePage, error) {
	limit := effectiveLimit(filter.Limit)
	var b sqlBuilder
	appendModuleBasePredicates(&b, filter)
	b.appendVersionBelowPredicate(filter.VersionBounds)
	if c := filter.Cursor; c != nil {
		b.addCond(fmt.Sprintf(
			"(d.normalized_source, d.repo_id, d.relative_path, d.line_number, d.module_name, d.scope_id) > (%s, %s, %s, %s, %s, %s)",
			b.addArg(c.NormalizedSource),
			b.addArg(c.RepoID),
			b.addArg(c.RelativePath),
			b.addArg(c.LineNumber),
			b.addArg(c.ModuleName),
			b.addArg(c.ScopeID),
		))
	}
	limitArg := b.addArg(limit + 1)

	var query string
	if strings.TrimSpace(filter.Source) != "" || strings.TrimSpace(filter.RepoID) != "" {
		// Materializing the selective catalog predicate anchors PostgreSQL on
		// terraform_module_declarations_source_ver_idx or
		// terraform_module_declarations_repo_kind_idx before joining
		// ingestion_scopes and scope_generations by primary key.
		query = `WITH matched AS MATERIALIZED (
    SELECT
        d.scope_id, d.generation_id, d.repo_id, d.relative_path, d.line_number,
        d.module_name, d.source, d.normalized_source, d.source_kind, d.raw_version,
        d.spec_kind, d.version_major, d.version_minor, d.version_patch, d.updated_at
    FROM terraform_module_declarations AS d` + b.whereClause() + `
)
SELECT
    d.scope_id, d.generation_id, d.repo_id, d.relative_path, d.line_number,
    d.module_name,
    ` + sanitizedModuleSourceExprSQL + ` AS source,
    d.normalized_source, d.source_kind,
    ` + sanitizedModuleRawVersionExprSQL + ` AS raw_version,
    d.spec_kind, d.version_major, d.version_minor, d.version_patch, d.updated_at
FROM matched AS d` + activeGenerationJoinSQL + `
ORDER BY d.normalized_source ASC, d.repo_id ASC, d.relative_path ASC,
         d.line_number ASC, d.module_name ASC, d.scope_id ASC
LIMIT ` + limitArg
	} else {
		query = `SELECT
    d.scope_id, d.generation_id, d.repo_id, d.relative_path, d.line_number,
    d.module_name,
    ` + sanitizedModuleSourceExprSQL + ` AS source,
    d.normalized_source, d.source_kind,
    ` + sanitizedModuleRawVersionExprSQL + ` AS raw_version,
    d.spec_kind, d.version_major, d.version_minor, d.version_patch, d.updated_at
FROM terraform_module_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
ORDER BY d.normalized_source ASC, d.repo_id ASC, d.relative_path ASC,
         d.line_number ASC, d.module_name ASC, d.scope_id ASC
LIMIT ` + limitArg
	}

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_modules"),
		query,
		b.args...,
	)
	if err != nil {
		return ModulePage{}, fmt.Errorf("list terraform modules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ModuleDeclarationRow, 0, limit)
	for rows.Next() {
		var row ModuleDeclarationRow
		var maj, minV, pat sql.NullInt64
		if err := rows.Scan(
			&row.ScopeID, &row.GenerationID, &row.RepoID, &row.RelativePath, &row.LineNumber,
			&row.ModuleName, &row.Source, &row.NormalizedSource, &row.SourceKind, &row.RawVersion,
			&row.SpecKind, &maj, &minV, &pat, &row.UpdatedAt,
		); err != nil {
			return ModulePage{}, fmt.Errorf("scan terraform module declaration: %w", err)
		}
		row.VersionMajor = intPtrFromNullInt64(maj)
		row.VersionMinor = intPtrFromNullInt64(minV)
		row.VersionPatch = intPtrFromNullInt64(pat)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return ModulePage{}, fmt.Errorf("iterate terraform module declarations: %w", err)
	}

	page := ModulePage{Rows: out, Groups: []ModuleGroupRow{}}
	if len(out) > limit {
		page.Truncated = true
		page.Rows = out[:limit]
		last := page.Rows[len(page.Rows)-1]
		page.NextCursor = &ModuleCursor{
			GroupBy:          GroupByNone,
			NormalizedSource: last.NormalizedSource,
			RepoID:           last.RepoID,
			RelativePath:     last.RelativePath,
			LineNumber:       last.LineNumber,
			ModuleName:       last.ModuleName,
			ScopeID:          last.ScopeID,
		}
	}
	return page, nil
}
