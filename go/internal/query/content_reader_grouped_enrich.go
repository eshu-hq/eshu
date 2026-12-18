// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"errors"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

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
