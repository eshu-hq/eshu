// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const repositoryCatalogIDExpr = "coalesce(payload->>'repo_id', payload->>'id', scope_id)"

// ListRepositories returns repository catalog entries from the relational data plane.
func (cr *ContentReader) ListRepositories(ctx context.Context) ([]RepositoryCatalogEntry, error) {
	if cr == nil || cr.db == nil {
		return nil, nil
	}

	rows, err := cr.db.QueryContext(ctx, `
		SELECT `+repositoryCatalogIDExpr+` AS id,
		       coalesce(payload->>'name', payload->>'repo_name', payload->>'repo_slug', scope_id) AS name,
		       coalesce(payload->>'path', '') AS path,
		       coalesce(payload->>'local_path', payload->>'path', '') AS local_path,
		       coalesce(payload->>'remote_url', '') AS remote_url,
		       coalesce(payload->>'repo_slug', '') AS repo_slug,
		       CASE WHEN coalesce(payload->>'remote_url', '') <> '' THEN true ELSE false END AS has_remote
		FROM ingestion_scopes
		WHERE scope_kind = 'repository'
		ORDER BY name, id
	`)
	if err != nil {
		return nil, fmt.Errorf("list repositories: %w", err)
	}
	defer func() { _ = rows.Close() }()

	repositories := make([]RepositoryCatalogEntry, 0)
	for rows.Next() {
		var repo RepositoryCatalogEntry
		if err := rows.Scan(
			&repo.ID,
			&repo.Name,
			&repo.Path,
			&repo.LocalPath,
			&repo.RemoteURL,
			&repo.RepoSlug,
			&repo.HasRemote,
		); err != nil {
			return nil, fmt.Errorf("scan repository catalog row: %w", err)
		}
		repositories = append(repositories, repo)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate repository catalog rows: %w", err)
	}
	return repositories, nil
}

// ListWorkloadIdentities returns workload handles from reducer read-model
// facts.
//
// This reads reducer_workload_identity (a GOVERNED reducer-derived kind per
// the #4784 ADR, docs/internal/design/4784-reducer-derived-fact-governance.md,
// pending its own W1 sdk/go/factschema struct) but only through a bound SQL
// predicate: `jsonb_array_elements_text` projects the payload's entity_keys
// array directly in the query, and no Go code ever hydrates the fact's full
// payload into a map[string]any for response assembly. Per the ADR, "SQL/
// indexed predicates may remain as filters; only row hydration/response
// assembly must decode typed" — there is no hydration step here to convert,
// so this stays as-is rather than adding an unused decode wrapper.
func (cr *ContentReader) ListWorkloadIdentities(
	ctx context.Context,
	limit int,
) ([]CatalogWorkloadIdentityEntry, bool, error) {
	if cr == nil || cr.db == nil {
		return nil, false, nil
	}
	if limit <= 0 {
		return nil, false, nil
	}
	access := querycontract.RepositoryAccessFilterFromContext(ctx)
	if access.Empty() {
		return nil, false, nil
	}

	query := `
		SELECT workload_name, repo_id, repo_name
		FROM (
			SELECT DISTINCT
			       CASE WHEN entity_key LIKE 'workload:%' THEN substring(entity_key FROM 10) ELSE entity_key END AS workload_name,
			       coalesce(scope.payload->>'repo_id', scope.payload->>'id', scope.scope_id) AS repo_id,
			       coalesce(scope.payload->>'name', scope.payload->>'repo_name', scope.payload->>'repo_slug', scope.scope_id) AS repo_name
			FROM fact_records facts
			JOIN ingestion_scopes scope ON scope.scope_id = facts.scope_id
			CROSS JOIN jsonb_array_elements_text(coalesce(facts.payload->'entity_keys', '[]'::jsonb)) AS entity_key
			WHERE scope.scope_kind = 'repository'
			  AND facts.fact_kind = 'reducer_workload_identity'
			  AND facts.domain_family = 'reducer_derived'
			  AND NOT facts.is_tombstone
	`
	args := []any{limit + 1}
	if access.Scoped() {
		query += `
			  AND (
				coalesce(scope.payload->>'repo_id', scope.payload->>'id', scope.scope_id) = ANY($2) OR
				scope.scope_id = ANY($3)
			  )
		`
		args = append(args, array.Of(access.AllowedRepositoryIDs), array.Of(access.AllowedScopeIDs))
	}
	query += `
		) AS identities
		ORDER BY workload_name COLLATE "C", repo_id COLLATE "C"
		LIMIT $1
	`
	rows, err := cr.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("list workload identities: %w", err)
	}
	defer func() { _ = rows.Close() }()

	identities := make([]CatalogWorkloadIdentityEntry, 0)
	for rows.Next() {
		var identity CatalogWorkloadIdentityEntry
		if err := rows.Scan(&identity.Name, &identity.RepoID, &identity.RepoName); err != nil {
			return nil, false, fmt.Errorf("scan workload identity catalog row: %w", err)
		}
		identity.Name = strings.TrimPrefix(identity.Name, "workload:")
		identities = append(identities, identity)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate workload identity catalog rows: %w", err)
	}
	truncated := len(identities) > limit
	if truncated {
		identities = identities[:limit]
	}
	return identities, truncated, nil
}

// ResolveRepository resolves one repository selector from the relational catalog.
func (cr *ContentReader) ResolveRepository(ctx context.Context, selector string) (*RepositoryCatalogEntry, error) {
	matches, err := cr.MatchRepositories(ctx, selector)
	if err != nil {
		return nil, err
	}
	switch len(matches) {
	case 0:
		return nil, nil
	case 1:
		repo := matches[0]
		return &repo, nil
	default:
		ids := make([]string, 0, len(matches))
		for _, repo := range matches {
			if repo.ID != "" {
				ids = append(ids, repo.ID)
			}
		}
		slices.Sort(ids)
		return nil, fmt.Errorf("repository selector %q matched multiple repositories: %s", selector, joinRepositoryIDs(ids))
	}
}

// MatchRepositories returns exact repository catalog matches for one selector.
func (cr *ContentReader) MatchRepositories(ctx context.Context, selector string) ([]RepositoryCatalogEntry, error) {
	if cr == nil || cr.db == nil {
		return nil, nil
	}

	rows, err := cr.db.QueryContext(ctx, `
		SELECT `+repositoryCatalogIDExpr+` AS id,
		       coalesce(payload->>'name', payload->>'repo_name', payload->>'repo_slug', scope_id) AS name,
		       coalesce(payload->>'path', '') AS path,
		       coalesce(payload->>'local_path', payload->>'path', '') AS local_path,
		       coalesce(payload->>'remote_url', '') AS remote_url,
		       coalesce(payload->>'repo_slug', '') AS repo_slug,
		       CASE WHEN coalesce(payload->>'remote_url', '') <> '' THEN true ELSE false END AS has_remote,
		       scope_id
		FROM ingestion_scopes
		WHERE scope_kind = 'repository'
		  AND (
			`+repositoryCatalogIDExpr+` = $1 OR
			scope_id = $1 OR
			payload->>'name' = $1 OR
			payload->>'repo_name' = $1 OR
			payload->>'repo_slug' = $1 OR
			payload->>'path' = $1 OR
			payload->>'local_path' = $1
		  )
		ORDER BY scope_id
	`, selector)
	if err != nil {
		return nil, fmt.Errorf("match repository catalog rows: %w", err)
	}
	defer func() { _ = rows.Close() }()

	repositories := make([]RepositoryCatalogEntry, 0, 1)
	for rows.Next() {
		var repo RepositoryCatalogEntry
		if err := rows.Scan(
			&repo.ID,
			&repo.Name,
			&repo.Path,
			&repo.LocalPath,
			&repo.RemoteURL,
			&repo.RepoSlug,
			&repo.HasRemote,
			&repo.ScopeID,
		); err != nil {
			return nil, fmt.Errorf("scan repository catalog match: %w", err)
		}
		repositories = append(repositories, repo)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate repository catalog matches: %w", err)
	}
	return repositories, nil
}

// MatchRepositoriesByIDs returns the catalog entries named by any of ids: a
// canonical repository id (the entry's repo_id/id) or an ingestion scope id
// (#8837). It is the one bounded catalog read the security-alert empty-answer
// classifier maps a scoped caller's grants to repository slugs with: one
// statement however many grants the caller holds. Callers bound the id set
// before reading. The scope_id disjunct probes the primary key; the id
// expression has no index, so that disjunct filters the repository-kind rows.
// Evidence: (#8837).
func (cr *ContentReader) MatchRepositoriesByIDs(ctx context.Context, ids []string) ([]RepositoryCatalogEntry, error) {
	if cr == nil || cr.db == nil {
		return nil, nil
	}

	rows, err := cr.db.QueryContext(ctx, `
		SELECT `+repositoryCatalogIDExpr+` AS id,
		       coalesce(payload->>'name', payload->>'repo_name', payload->>'repo_slug', scope_id) AS name,
		       coalesce(payload->>'path', '') AS path,
		       coalesce(payload->>'local_path', payload->>'path', '') AS local_path,
		       coalesce(payload->>'remote_url', '') AS remote_url,
		       coalesce(payload->>'repo_slug', '') AS repo_slug,
		       CASE WHEN coalesce(payload->>'remote_url', '') <> '' THEN true ELSE false END AS has_remote,
		       scope_id
		FROM ingestion_scopes
		WHERE scope_kind = 'repository'
		  AND (
			`+repositoryCatalogIDExpr+` = ANY($1) OR
			scope_id = ANY($1)
		  )
		ORDER BY scope_id
	`, array.Of(ids))
	if err != nil {
		return nil, fmt.Errorf("match repository catalog rows by ids: %w", err)
	}
	defer func() { _ = rows.Close() }()

	repositories := make([]RepositoryCatalogEntry, 0, len(ids))
	for rows.Next() {
		var repo RepositoryCatalogEntry
		if err := rows.Scan(
			&repo.ID,
			&repo.Name,
			&repo.Path,
			&repo.LocalPath,
			&repo.RemoteURL,
			&repo.RepoSlug,
			&repo.HasRemote,
			&repo.ScopeID,
		); err != nil {
			return nil, fmt.Errorf("scan repository catalog match by ids: %w", err)
		}
		repositories = append(repositories, repo)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate repository catalog matches by ids: %w", err)
	}
	return repositories, nil
}

func joinRepositoryIDs(ids []string) string {
	return strings.Join(ids, ", ")
}

func classifyRepoNameEnrichError(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	default:
		return "catalog_read_error"
	}
}

// recordGroupedRepoNameEnrichDegraded emits redacted operator signals when
// best-effort repo_name enrichment for grouped file search fails, keeping raw
// driver/SQL error text out of spans and logs.
func recordGroupedRepoNameEnrichDegraded(
	ctx context.Context,
	logger *slog.Logger,
	groupCount, repoIDCount int,
	err error,
) {
	errClass := classifyRepoNameEnrichError(err)
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(
		attribute.Bool("eshu.content_search.repo_name_enrich_degraded", true),
		attribute.String("eshu.content_search.repo_name_enrich_error_class", errClass),
	)
	span.AddEvent("query.content_search.repo_name_enrich_degraded", trace.WithAttributes(
		attribute.String("error_class", errClass),
		attribute.Int("group_count", groupCount),
		attribute.Int("repo_id_count", repoIDCount),
	))
	if logger == nil {
		logger = slog.Default()
	}
	logger.WarnContext(ctx, "grouped content search repo_name enrichment degraded",
		slog.String("error_class", errClass),
		slog.Int("group_count", groupCount),
		slog.Int("repo_id_count", repoIDCount),
	)
}

func (cr *ContentReader) enrichGroupedRepoNames(ctx context.Context, groups []querycontract.RepoContentMatchGroup) {
	if len(groups) == 0 {
		return
	}
	ids := make([]string, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		if g.RepoID == "" {
			continue
		}
		if _, ok := seen[g.RepoID]; ok {
			continue
		}
		seen[g.RepoID] = struct{}{}
		ids = append(ids, g.RepoID)
	}
	if len(ids) == 0 {
		return
	}
	entries, err := cr.MatchRepositoriesByIDs(ctx, ids)
	if err != nil {
		recordGroupedRepoNameEnrichDegraded(ctx, cr.unscoped.logger, len(groups), len(ids), err)
		return
	}
	names := make(map[string]string, len(entries)*2)
	for _, entry := range entries {
		if entry.Name == "" {
			continue
		}
		if entry.ScopeID != "" {
			names[entry.ScopeID] = entry.Name
		}
		if entry.ID != "" {
			names[entry.ID] = entry.Name
		}
	}
	for i := range groups {
		groups[i].RepoName = names[groups[i].RepoID]
	}
}
