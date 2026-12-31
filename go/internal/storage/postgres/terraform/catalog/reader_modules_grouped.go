// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func (r *Reader) listModulesGroupedBySource(ctx context.Context, filter ModuleFilter) (ModulePage, error) {
	limit := effectiveLimit(filter.Limit)
	var b sqlBuilder
	appendModuleBasePredicates(&b, filter)
	b.appendVersionBelowPredicate(filter.VersionBounds)
	if c := filter.Cursor; c != nil {
		b.addCond(fmt.Sprintf(
			"(d.normalized_source, d.source_kind) > (%s, %s)",
			b.addArg(c.NormalizedSource),
			b.addArg(c.SourceKind),
		))
	}
	limitArg := b.addArg(limit + 1)

	query := `SELECT
    d.normalized_source,
    d.source_kind,
    COUNT(*) AS declaration_count,
    COUNT(DISTINCT NULLIF(d.repo_id, '')) AS consumer_count,
    COALESCE((ARRAY_AGG(DISTINCT d.repo_id ORDER BY d.repo_id) FILTER (WHERE d.repo_id <> ''))[1:200], '{}'::text[]) AS consumer_repo_ids
FROM terraform_module_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
GROUP BY d.normalized_source, d.source_kind
ORDER BY d.normalized_source ASC, d.source_kind ASC
LIMIT ` + limitArg

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_modules_by_source"),
		query,
		b.args...,
	)
	if err != nil {
		return ModulePage{}, fmt.Errorf("list terraform modules grouped by source: %w", err)
	}
	defer func() { _ = rows.Close() }()

	groups := make([]ModuleGroupRow, 0, limit)
	for rows.Next() {
		var g ModuleGroupRow
		var consumerRepos array.StringArray
		if err := rows.Scan(&g.NormalizedSource, &g.SourceKind, &g.DeclarationCount, &g.ConsumerCount, &consumerRepos); err != nil {
			return ModulePage{}, fmt.Errorf("scan terraform module source group: %w", err)
		}
		g.ConsumerRepoIDs = []string(consumerRepos)
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return ModulePage{}, fmt.Errorf("iterate terraform module source groups: %w", err)
	}

	page := ModulePage{Rows: []ModuleDeclarationRow{}, Groups: groups}
	if len(groups) > limit {
		page.Truncated = true
		page.Groups = groups[:limit]
		last := page.Groups[len(page.Groups)-1]
		page.NextCursor = &ModuleCursor{
			GroupBy:          GroupBySource,
			NormalizedSource: last.NormalizedSource,
			SourceKind:       last.SourceKind,
		}
	}
	return page, nil
}

func (r *Reader) listModulesGroupedBySourceVersion(ctx context.Context, filter ModuleFilter) (ModulePage, error) {
	limit := effectiveLimit(filter.Limit)
	var b sqlBuilder
	appendModuleBasePredicates(&b, filter)
	b.appendVersionBelowPredicate(filter.VersionBounds)
	if c := filter.Cursor; c != nil {
		b.addCond(fmt.Sprintf(
			"(d.normalized_source, d.source_kind, COALESCE(d.version_major, -1), COALESCE(d.version_minor, -1), COALESCE(d.version_patch, -1), %s, d.spec_kind) > (%s, %s, %s, %s, %s, %s, %s)",
			sanitizedModuleRawVersionExprSQL,
			b.addArg(c.NormalizedSource),
			b.addArg(c.SourceKind),
			b.addArg(c.VersionMajor),
			b.addArg(c.VersionMinor),
			b.addArg(c.VersionPatch),
			b.addArg(c.RawVersion),
			b.addArg(c.SpecKind),
		))
	}
	limitArg := b.addArg(limit + 1)

	query := `SELECT
    d.normalized_source,
    d.source_kind,
    ` + sanitizedModuleRawVersionExprSQL + ` AS raw_version,
    d.spec_kind,
    d.version_major,
    d.version_minor,
    d.version_patch,
    COUNT(*) AS declaration_count,
    COUNT(DISTINCT NULLIF(d.repo_id, '')) AS consumer_count,
    COALESCE((ARRAY_AGG(DISTINCT d.repo_id ORDER BY d.repo_id) FILTER (WHERE d.repo_id <> ''))[1:200], '{}'::text[]) AS consumer_repo_ids
FROM terraform_module_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
GROUP BY d.normalized_source, d.source_kind, ` + sanitizedModuleRawVersionExprSQL + `, d.spec_kind, d.version_major, d.version_minor, d.version_patch
ORDER BY d.normalized_source ASC,
         d.source_kind ASC,
         COALESCE(d.version_major, -1) ASC,
         COALESCE(d.version_minor, -1) ASC,
         COALESCE(d.version_patch, -1) ASC,
         ` + sanitizedModuleRawVersionExprSQL + ` ASC,
         d.spec_kind ASC
LIMIT ` + limitArg

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_modules_by_source_version"),
		query,
		b.args...,
	)
	if err != nil {
		return ModulePage{}, fmt.Errorf("list terraform modules grouped by source_version: %w", err)
	}
	defer func() { _ = rows.Close() }()

	groups := make([]ModuleGroupRow, 0, limit)
	for rows.Next() {
		var g ModuleGroupRow
		var maj, minV, pat sql.NullInt64
		var consumerRepos array.StringArray
		if err := rows.Scan(
			&g.NormalizedSource, &g.SourceKind, &g.RawVersion, &g.SpecKind,
			&maj, &minV, &pat, &g.DeclarationCount, &g.ConsumerCount, &consumerRepos,
		); err != nil {
			return ModulePage{}, fmt.Errorf("scan terraform module source_version group: %w", err)
		}
		g.VersionMajor = intPtrFromNullInt64(maj)
		g.VersionMinor = intPtrFromNullInt64(minV)
		g.VersionPatch = intPtrFromNullInt64(pat)
		g.ConsumerRepoIDs = []string(consumerRepos)
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return ModulePage{}, fmt.Errorf("iterate terraform module source_version groups: %w", err)
	}

	page := ModulePage{Rows: []ModuleDeclarationRow{}, Groups: groups}
	if len(groups) > limit {
		page.Truncated = true
		page.Groups = groups[:limit]
		last := page.Groups[len(page.Groups)-1]
		page.NextCursor = &ModuleCursor{
			GroupBy:          GroupBySourceVersion,
			NormalizedSource: last.NormalizedSource,
			SourceKind:       last.SourceKind,
			VersionMajor:     coalesceInt(last.VersionMajor, -1),
			VersionMinor:     coalesceInt(last.VersionMinor, -1),
			VersionPatch:     coalesceInt(last.VersionPatch, -1),
			RawVersion:       last.RawVersion,
			SpecKind:         last.SpecKind,
		}
	}
	return page, nil
}

func (r *Reader) listModulesGroupedByRepo(ctx context.Context, filter ModuleFilter) (ModulePage, error) {
	limit := effectiveLimit(filter.Limit)
	var b sqlBuilder
	appendModuleBasePredicates(&b, filter)
	b.appendVersionBelowPredicate(filter.VersionBounds)
	if c := filter.Cursor; c != nil {
		b.addCond(fmt.Sprintf(
			"(d.repo_id, d.normalized_source, d.source_kind) > (%s, %s, %s)",
			b.addArg(c.RepoID),
			b.addArg(c.NormalizedSource),
			b.addArg(c.SourceKind),
		))
	}
	limitArg := b.addArg(limit + 1)

	query := `SELECT
    d.repo_id,
    d.normalized_source,
    d.source_kind,
    COUNT(*) AS declaration_count,
    COUNT(DISTINCT NULLIF(d.repo_id, '')) AS consumer_count
FROM terraform_module_declarations AS d` + activeGenerationJoinSQL + b.whereClause() + `
GROUP BY d.repo_id, d.normalized_source, d.source_kind
ORDER BY d.repo_id ASC, d.normalized_source ASC, d.source_kind ASC
LIMIT ` + limitArg

	rows, err := r.queryer.QueryContext(
		db.WithQuerySummary(ctx, "terraform_catalog.list_modules_by_repo"),
		query,
		b.args...,
	)
	if err != nil {
		return ModulePage{}, fmt.Errorf("list terraform modules grouped by repo: %w", err)
	}
	defer func() { _ = rows.Close() }()

	groups := make([]ModuleGroupRow, 0, limit)
	for rows.Next() {
		var g ModuleGroupRow
		if err := rows.Scan(&g.RepoID, &g.NormalizedSource, &g.SourceKind, &g.DeclarationCount, &g.ConsumerCount); err != nil {
			return ModulePage{}, fmt.Errorf("scan terraform module repo group: %w", err)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		return ModulePage{}, fmt.Errorf("iterate terraform module repo groups: %w", err)
	}

	page := ModulePage{Rows: []ModuleDeclarationRow{}, Groups: groups}
	if len(groups) > limit {
		page.Truncated = true
		page.Groups = groups[:limit]
		last := page.Groups[len(page.Groups)-1]
		page.NextCursor = &ModuleCursor{
			GroupBy:          GroupByRepo,
			RepoID:           last.RepoID,
			NormalizedSource: last.NormalizedSource,
			SourceKind:       last.SourceKind,
		}
	}
	return page, nil
}
