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

// Reader executes bounded, active-generation, grant-enforced reads over
// terraform_provider_declarations and terraform_module_declarations.
type Reader struct {
	queryer db.Queryer
}

// NewReader constructs a read-only Terraform catalog store.
func NewReader(queryer db.Queryer) *Reader {
	return &Reader{queryer: queryer}
}

// ListProviders returns one bounded page of active provider declarations or
// grouped rollups.
func (r *Reader) ListProviders(ctx context.Context, filter ProviderFilter) (ProviderPage, error) {
	if r == nil || r.queryer == nil {
		return ProviderPage{}, fmt.Errorf("terraform catalog reader database is required")
	}
	if emptyScopedGrant(filter.Scoped, filter.AllowedRepoIDs, filter.AllowedScopeIDs) {
		return ProviderPage{Rows: []ProviderDeclarationRow{}, Groups: []ProviderGroupRow{}}, nil
	}

	groupBy := strings.TrimSpace(filter.GroupBy)
	if groupBy == "" {
		groupBy = GroupByNone
	}
	switch groupBy {
	case GroupByNone:
		return r.listProvidersUngrouped(ctx, filter)
	case GroupByProviderSource:
		return r.listProvidersGroupedBySource(ctx, filter)
	case GroupByVersion:
		return r.listProvidersGroupedByVersion(ctx, filter)
	case GroupByRepo:
		return r.listProvidersGroupedByRepo(ctx, filter)
	default:
		return ProviderPage{}, fmt.Errorf("unsupported provider group_by %q", groupBy)
	}
}

// CountExcludedProviders counts active provider declarations matching base
// filters that cannot be placed relative to filter.VersionBounds.
func (r *Reader) CountExcludedProviders(ctx context.Context, filter ProviderFilter) (ExcludedSummary, error) {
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
	appendProviderBasePredicates(&b, filter)
	b.appendUndecidedVersionPredicate(filter.VersionBounds)

	query := `SELECT d.spec_kind, COUNT(*) AS excluded_count
FROM terraform_provider_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
GROUP BY d.spec_kind
ORDER BY d.spec_kind ASC`

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.count_excluded_providers"),
		query,
		b.args...,
	)
	if err != nil {
		return ExcludedSummary{}, fmt.Errorf("count excluded terraform providers: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var specKind string
		var count int
		if err := rows.Scan(&specKind, &count); err != nil {
			return ExcludedSummary{}, fmt.Errorf("scan excluded terraform provider count: %w", err)
		}
		if count > 0 {
			summary.BySpecKind[specKind] += count
			summary.Total += count
		}
	}
	if err := rows.Err(); err != nil {
		return ExcludedSummary{}, fmt.Errorf("iterate excluded terraform provider counts: %w", err)
	}
	return summary, nil
}

func appendProviderBasePredicates(b *sqlBuilder, filter ProviderFilter) {
	if src := strings.TrimSpace(filter.ProviderSource); src != "" {
		b.addCond("d.provider_source = " + b.addArg(src))
	}
	if repo := strings.TrimSpace(filter.RepoID); repo != "" {
		b.addCond("d.repo_id = " + b.addArg(repo))
	}
	if kind := strings.TrimSpace(filter.SourceKind); kind != "" {
		b.addCond("d.source_kind = " + b.addArg(kind))
	}
	b.appendGrantPredicate(filter.Scoped, filter.AllowedRepoIDs, filter.AllowedScopeIDs)
}

func (r *Reader) listProvidersUngrouped(ctx context.Context, filter ProviderFilter) (ProviderPage, error) {
	limit := effectiveLimit(filter.Limit)
	var b sqlBuilder
	appendProviderBasePredicates(&b, filter)
	b.appendVersionBelowPredicate(filter.VersionBounds)
	if c := filter.Cursor; c != nil {
		b.addCond(fmt.Sprintf(
			"(d.provider_source, d.repo_id, d.source_kind, d.relative_path, d.line_number, d.provider_name, d.provider_alias, d.scope_id) > (%s, %s, %s, %s, %s, %s, %s, %s)",
			b.addArg(c.ProviderSource),
			b.addArg(c.RepoID),
			b.addArg(c.SourceKind),
			b.addArg(c.RelativePath),
			b.addArg(c.LineNumber),
			b.addArg(c.ProviderName),
			b.addArg(c.ProviderAlias),
			b.addArg(c.ScopeID),
		))
	}
	limitArg := b.addArg(limit + 1)

	var query string
	if strings.TrimSpace(filter.ProviderSource) != "" || strings.TrimSpace(filter.RepoID) != "" {
		// Materializing the selective catalog predicate anchors PostgreSQL on
		// terraform_provider_declarations_source_ver_idx or
		// terraform_provider_declarations_repo_kind_idx before joining
		// ingestion_scopes and scope_generations by primary key.
		query = `WITH matched AS MATERIALIZED (
    SELECT
        d.scope_id, d.generation_id, d.repo_id, d.relative_path, d.line_number,
        d.provider_name, d.provider_source, d.source_kind, d.raw_version, d.constraints,
        d.spec_kind, d.version_major, d.version_minor, d.version_patch, d.hash_count,
        d.provider_alias, d.updated_at
    FROM terraform_provider_declarations AS d` + b.whereClause() + `
)
SELECT
    d.scope_id, d.generation_id, d.repo_id, d.relative_path, d.line_number,
    d.provider_name, d.provider_source, d.source_kind, d.raw_version, d.constraints,
    d.spec_kind, d.version_major, d.version_minor, d.version_patch, d.hash_count,
    d.provider_alias, d.updated_at
FROM matched AS d` + activeGenerationJoinSQL + `
ORDER BY d.provider_source ASC, d.repo_id ASC, d.source_kind ASC, d.relative_path ASC,
         d.line_number ASC, d.provider_name ASC, d.provider_alias ASC, d.scope_id ASC
LIMIT ` + limitArg
	} else {
		query = `SELECT
    d.scope_id, d.generation_id, d.repo_id, d.relative_path, d.line_number,
    d.provider_name, d.provider_source, d.source_kind, d.raw_version, d.constraints,
    d.spec_kind, d.version_major, d.version_minor, d.version_patch, d.hash_count,
    d.provider_alias, d.updated_at
FROM terraform_provider_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
ORDER BY d.provider_source ASC, d.repo_id ASC, d.source_kind ASC, d.relative_path ASC,
         d.line_number ASC, d.provider_name ASC, d.provider_alias ASC, d.scope_id ASC
LIMIT ` + limitArg
	}

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_providers"),
		query,
		b.args...,
	)
	if err != nil {
		return ProviderPage{}, fmt.Errorf("list terraform providers: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]ProviderDeclarationRow, 0, limit)
	for rows.Next() {
		var row ProviderDeclarationRow
		var maj, minV, pat sql.NullInt64
		if err := rows.Scan(
			&row.ScopeID, &row.GenerationID, &row.RepoID, &row.RelativePath, &row.LineNumber,
			&row.ProviderName, &row.ProviderSource, &row.SourceKind, &row.RawVersion, &row.Constraints,
			&row.SpecKind, &maj, &minV, &pat, &row.HashCount, &row.ProviderAlias, &row.UpdatedAt,
		); err != nil {
			return ProviderPage{}, fmt.Errorf("scan terraform provider declaration: %w", err)
		}
		row.VersionMajor = intPtrFromNullInt64(maj)
		row.VersionMinor = intPtrFromNullInt64(minV)
		row.VersionPatch = intPtrFromNullInt64(pat)
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return ProviderPage{}, fmt.Errorf("iterate terraform provider declarations: %w", err)
	}

	page := ProviderPage{Rows: out, Groups: []ProviderGroupRow{}}
	if len(out) > limit {
		page.Truncated = true
		page.Rows = out[:limit]
		last := page.Rows[len(page.Rows)-1]
		page.NextCursor = &ProviderCursor{
			GroupBy:        GroupByNone,
			ProviderSource: last.ProviderSource,
			RepoID:         last.RepoID,
			SourceKind:     last.SourceKind,
			RelativePath:   last.RelativePath,
			LineNumber:     last.LineNumber,
			ProviderName:   last.ProviderName,
			ProviderAlias:  last.ProviderAlias,
			ScopeID:        last.ScopeID,
		}
	}
	return page, nil
}

func (r *Reader) listProvidersGroupedBySource(ctx context.Context, filter ProviderFilter) (ProviderPage, error) {
	limit := effectiveLimit(filter.Limit)
	var b sqlBuilder
	appendProviderBasePredicates(&b, filter)
	b.appendVersionBelowPredicate(filter.VersionBounds)
	if c := filter.Cursor; c != nil {
		b.addCond("d.provider_source > " + b.addArg(c.ProviderSource))
	}
	limitArg := b.addArg(limit + 1)

	query := `SELECT
    d.provider_source,
    COUNT(*) AS declaration_count,
    COUNT(DISTINCT NULLIF(d.repo_id, '')) AS repo_count,
    COUNT(*) FILTER (WHERE d.spec_kind = 'exact') AS exact_count,
    COALESCE((ARRAY_AGG(d.raw_version ORDER BY d.version_major ASC, d.version_minor ASC NULLS LAST, d.version_patch ASC NULLS LAST, d.raw_version ASC) FILTER (WHERE d.spec_kind IN ('exact', 'partial') AND d.version_major IS NOT NULL))[1], '') AS min_version,
    COALESCE((ARRAY_AGG(d.raw_version ORDER BY d.version_major DESC, d.version_minor DESC NULLS LAST, d.version_patch DESC NULLS LAST, d.raw_version DESC) FILTER (WHERE d.spec_kind IN ('exact', 'partial') AND d.version_major IS NOT NULL))[1], '') AS max_version
FROM terraform_provider_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
GROUP BY d.provider_source
ORDER BY d.provider_source ASC
LIMIT ` + limitArg

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_providers_by_source"),
		query,
		b.args...,
	)
	if err != nil {
		return ProviderPage{}, fmt.Errorf("list terraform providers grouped by source: %w", err)
	}
	defer func() { _ = rows.Close() }()

	groups := make([]ProviderGroupRow, 0, limit)
	for rows.Next() {
		var g ProviderGroupRow
		if err := rows.Scan(&g.ProviderSource, &g.DeclarationCount, &g.RepoCount, &g.ExactCount, &g.MinVersion, &g.MaxVersion); err != nil {
			return ProviderPage{}, fmt.Errorf("scan terraform provider source group: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return ProviderPage{}, fmt.Errorf("iterate terraform provider source groups: %w", err)
	}

	page := ProviderPage{Rows: []ProviderDeclarationRow{}, Groups: groups}
	if len(groups) > limit {
		page.Truncated = true
		page.Groups = groups[:limit]
		last := page.Groups[len(page.Groups)-1]
		page.NextCursor = &ProviderCursor{
			GroupBy:        GroupByProviderSource,
			ProviderSource: last.ProviderSource,
		}
	}
	return page, nil
}

func (r *Reader) listProvidersGroupedByVersion(ctx context.Context, filter ProviderFilter) (ProviderPage, error) {
	limit := effectiveLimit(filter.Limit)
	var b sqlBuilder
	appendProviderBasePredicates(&b, filter)
	b.appendVersionBelowPredicate(filter.VersionBounds)
	if c := filter.Cursor; c != nil {
		b.addCond(fmt.Sprintf(
			"(d.provider_source, COALESCE(d.version_major, -1), COALESCE(d.version_minor, -1), COALESCE(d.version_patch, -1), d.raw_version, d.spec_kind) > (%s, %s, %s, %s, %s, %s)",
			b.addArg(c.ProviderSource),
			b.addArg(c.VersionMajor),
			b.addArg(c.VersionMinor),
			b.addArg(c.VersionPatch),
			b.addArg(c.RawVersion),
			b.addArg(c.SpecKind),
		))
	}
	limitArg := b.addArg(limit + 1)

	query := `SELECT
    d.provider_source,
    d.raw_version,
    d.spec_kind,
    d.version_major,
    d.version_minor,
    d.version_patch,
    COUNT(*) AS declaration_count,
    COUNT(DISTINCT NULLIF(d.repo_id, '')) AS repo_count
FROM terraform_provider_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
GROUP BY d.provider_source, d.raw_version, d.spec_kind, d.version_major, d.version_minor, d.version_patch
ORDER BY d.provider_source ASC,
         COALESCE(d.version_major, -1) ASC,
         COALESCE(d.version_minor, -1) ASC,
         COALESCE(d.version_patch, -1) ASC,
         d.raw_version ASC,
         d.spec_kind ASC
LIMIT ` + limitArg

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_providers_by_version"),
		query,
		b.args...,
	)
	if err != nil {
		return ProviderPage{}, fmt.Errorf("list terraform providers grouped by version: %w", err)
	}
	defer func() { _ = rows.Close() }()

	groups := make([]ProviderGroupRow, 0, limit)
	for rows.Next() {
		var g ProviderGroupRow
		var maj, minV, pat sql.NullInt64
		if err := rows.Scan(
			&g.ProviderSource, &g.RawVersion, &g.SpecKind,
			&maj, &minV, &pat, &g.DeclarationCount, &g.RepoCount,
		); err != nil {
			return ProviderPage{}, fmt.Errorf("scan terraform provider version group: %w", err)
		}
		g.VersionMajor = intPtrFromNullInt64(maj)
		g.VersionMinor = intPtrFromNullInt64(minV)
		g.VersionPatch = intPtrFromNullInt64(pat)
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return ProviderPage{}, fmt.Errorf("iterate terraform provider version groups: %w", err)
	}

	page := ProviderPage{Rows: []ProviderDeclarationRow{}, Groups: groups}
	if len(groups) > limit {
		page.Truncated = true
		page.Groups = groups[:limit]
		last := page.Groups[len(page.Groups)-1]
		page.NextCursor = &ProviderCursor{
			GroupBy:        GroupByVersion,
			ProviderSource: last.ProviderSource,
			VersionMajor:   coalesceInt(last.VersionMajor, -1),
			VersionMinor:   coalesceInt(last.VersionMinor, -1),
			VersionPatch:   coalesceInt(last.VersionPatch, -1),
			RawVersion:     last.RawVersion,
			SpecKind:       last.SpecKind,
		}
	}
	return page, nil
}

func (r *Reader) listProvidersGroupedByRepo(ctx context.Context, filter ProviderFilter) (ProviderPage, error) {
	limit := effectiveLimit(filter.Limit)
	var b sqlBuilder
	appendProviderBasePredicates(&b, filter)
	b.appendVersionBelowPredicate(filter.VersionBounds)
	if c := filter.Cursor; c != nil {
		b.addCond(fmt.Sprintf(
			"(d.repo_id, d.provider_source) > (%s, %s)",
			b.addArg(c.RepoID),
			b.addArg(c.ProviderSource),
		))
	}
	limitArg := b.addArg(limit + 1)

	query := `SELECT
    d.repo_id,
    d.provider_source,
    COUNT(*) AS declaration_count,
    ARRAY_AGG(DISTINCT d.source_kind ORDER BY d.source_kind) AS source_kinds
FROM terraform_provider_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
GROUP BY d.repo_id, d.provider_source
ORDER BY d.repo_id ASC, d.provider_source ASC
LIMIT ` + limitArg

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_providers_by_repo"),
		query,
		b.args...,
	)
	if err != nil {
		return ProviderPage{}, fmt.Errorf("list terraform providers grouped by repo: %w", err)
	}
	defer func() { _ = rows.Close() }()

	groups := make([]ProviderGroupRow, 0, limit)
	for rows.Next() {
		var g ProviderGroupRow
		var kinds array.StringArray
		if err := rows.Scan(&g.RepoID, &g.ProviderSource, &g.DeclarationCount, &kinds); err != nil {
			return ProviderPage{}, fmt.Errorf("scan terraform provider repo group: %w", err)
		}
		g.SourceKinds = []string(kinds)
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return ProviderPage{}, fmt.Errorf("iterate terraform provider repo groups: %w", err)
	}

	page := ProviderPage{Rows: []ProviderDeclarationRow{}, Groups: groups}
	if len(groups) > limit {
		page.Truncated = true
		page.Groups = groups[:limit]
		last := page.Groups[len(page.Groups)-1]
		page.NextCursor = &ProviderCursor{
			GroupBy:        GroupByRepo,
			RepoID:         last.RepoID,
			ProviderSource: last.ProviderSource,
		}
	}
	return page, nil
}
