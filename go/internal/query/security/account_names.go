// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"sort"
	"strings"

	"go.opentelemetry.io/otel/trace"
)

// accountNamesByIDCypher resolves human-readable AWS account display names from
// materialized aws_organizations_account (priority 1) or aws_account (IAM
// account alias, priority 2) CloudResource nodes using the indexed
// resource_type and resource_id lookup properties (zero label scans, zero
// OPTIONAL MATCH).
const accountNamesByIDCypher = `UNWIND $account_ids AS acct_id
MATCH (a:CloudResource)
WHERE a.resource_type IN ['aws_organizations_account', 'aws_account']
  AND (a.resource_id = acct_id OR a.account_id = acct_id)
  AND trim(coalesce(a.name, '')) <> ''
  AND trim(coalesce(a.name, '')) <> acct_id
RETURN acct_id AS account_id,
       coalesce(a.name, '') AS account_name,
       CASE WHEN a.resource_type = 'aws_organizations_account' THEN 0 ELSE 1 END AS priority
ORDER BY acct_id ASC, priority ASC`

func (h *Handler) hydrateAccountNames(ctx context.Context, route string, accountIDs []string) map[string]string {
	if h == nil || h.Neo4j == nil || len(accountIDs) == 0 {
		return nil
	}
	unique := dedupSortedNonEmpty(accountIDs)
	if len(unique) == 0 {
		return nil
	}
	rows, err := h.Neo4j.Run(ctx, accountNamesByIDCypher, map[string]any{
		"account_ids": unique,
	})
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
