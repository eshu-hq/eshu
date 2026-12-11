// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"go.opentelemetry.io/otel/trace"
)

// buildAccountNamesByIDQuery resolves human-readable AWS account display names
// from materialized aws_organizations_account (priority 0) or aws_account (IAM
// account alias, priority 1) CloudResource nodes anchored on the
// cloud_resource_type index. When access is scoped, candidate nodes are
// strictly restricted to allowed_scope_ids so ungranted account metadata is
// never disclosed.
func buildAccountNamesByIDQuery(
	access querycontract.RepositoryAccessFilter,
	accountIDs []string,
) (string, map[string]any) {
	params := map[string]any{
		"account_ids": accountIDs,
	}
	scopeClause := ""
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		scopeClause = "\n  AND a.scope_id IN $allowed_scope_ids"
	}
	cypher := "UNWIND $account_ids AS acct_id\n" +
		"MATCH (a:CloudResource)\n" +
		"WHERE a.resource_type IN ['aws_organizations_account', 'aws_account']\n" +
		"  AND (a.resource_id = acct_id OR a.account_id = acct_id)\n" +
		"  AND trim(coalesce(a.name, '')) <> ''\n" +
		"  AND trim(coalesce(a.name, '')) <> acct_id" + scopeClause + "\n" +
		"RETURN acct_id AS account_id,\n" +
		"       coalesce(a.name, '') AS account_name,\n" +
		"       CASE WHEN a.resource_type = 'aws_organizations_account' THEN 0 ELSE 1 END AS priority\n" +
		"ORDER BY acct_id ASC, priority ASC, a.name ASC, a.uid ASC"
	return cypher, params
}

func (h *Handler) hydrateAccountNames(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	route string,
	accountIDs []string,
) map[string]string {
	if h == nil || h.Neo4j == nil || len(accountIDs) == 0 || access.Empty() {
		return nil
	}
	unique := dedupSortedNonEmpty(accountIDs)
	if len(unique) == 0 {
		return nil
	}
	cypher, params := buildAccountNamesByIDQuery(access, unique)
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		trace.SpanFromContext(ctx).RecordError(err)
		if h.Logger != nil {
			h.Logger.WarnContext(ctx, "account_name hydration query failed; continuing with account_id only",
				"route", route,
				"account_count", len(unique),
				"error", truncateText(err.Error(), 256),
			)
		}
		return nil
	}
	names := make(map[string]string, len(rows))
	for _, row := range rows {
		acctID := stringValue(row["account_id"])
		acctName := stringValue(row["account_name"])
		if acctID != "" && acctName != "" {
			if _, exists := names[acctID]; !exists {
				names[acctID] = acctName
			}
		}
	}
	return names
}

func dedupSortedNonEmpty(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" || strings.EqualFold(v, "unknown") {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
