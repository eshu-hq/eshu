// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"strings"
)

const defaultLookupBatchSize = 500

// GraphQueryRunner executes read-only graph queries for GraphResourceLookup.
// Declared locally so this package never imports storage/cypher directly.
type GraphQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

// ResourceQuery specifies the bounded set of verified resource anchors
// extracted from active findings for one cloud account.
type ResourceQuery struct {
	AccountID   string
	ARNs        []string
	ResourceIDs []string
	UIDs        []string
}

// ResolvedResource identifies one committed :CloudResource node matched by an
// indexed anchor query.
type ResolvedResource struct {
	UID          string
	ARN          string
	ResourceID   string
	ResourceType string
	AccountID    string
	ScopeID      string
}

// ResourceLookup resolves candidate :CloudResource nodes for active findings
// without fabricating missing nodes.
type ResourceLookup interface {
	ResolveResources(ctx context.Context, query ResourceQuery) ([]ResolvedResource, error)
}

const lookupResourcesByARNsCypher = `UNWIND $arns AS target_arn
MATCH (r:CloudResource {arn: target_arn})
WHERE r.account_id = $account_id
RETURN r.uid AS uid,
       coalesce(r.arn, '') AS arn,
       coalesce(r.resource_id, '') AS resource_id,
       coalesce(r.resource_type, '') AS resource_type,
       coalesce(r.account_id, '') AS account_id,
       coalesce(r.scope_id, '') AS scope_id`

const lookupResourcesByIDsCypher = `UNWIND $resource_ids AS target_rid
MATCH (r:CloudResource {resource_id: target_rid})
WHERE r.account_id = $account_id
RETURN r.uid AS uid,
       coalesce(r.arn, '') AS arn,
       coalesce(r.resource_id, '') AS resource_id,
       coalesce(r.resource_type, '') AS resource_type,
       coalesce(r.account_id, '') AS account_id,
       coalesce(r.scope_id, '') AS scope_id`

const lookupResourcesByUIDsCypher = `UNWIND $uids AS target_uid
MATCH (r:CloudResource {uid: target_uid})
WHERE r.account_id = $account_id
RETURN r.uid AS uid,
       coalesce(r.arn, '') AS arn,
       coalesce(r.resource_id, '') AS resource_id,
       coalesce(r.resource_type, '') AS resource_type,
       coalesce(r.account_id, '') AS account_id,
       coalesce(r.scope_id, '') AS scope_id`

// GraphResourceLookup resolves existing :CloudResource nodes from the canonical
// graph using strictly indexed ARN, resource_id, and uid anchors.
type GraphResourceLookup struct {
	Graph GraphQueryRunner
}

// ResolveResources executes indexed :CloudResource lookups for query within
// query.AccountID and deduplicates matching rows by UID.
func (l GraphResourceLookup) ResolveResources(ctx context.Context, query ResourceQuery) ([]ResolvedResource, error) {
	if l.Graph == nil || strings.TrimSpace(query.AccountID) == "" {
		return nil, nil
	}
	byUID := make(map[string]ResolvedResource)
	runBatch := func(cypher, paramName string, values []string) error {
		if len(values) == 0 {
			return nil
		}
		for start := 0; start < len(values); start += defaultLookupBatchSize {
			end := min(start+defaultLookupBatchSize, len(values))
			rows, err := l.Graph.Run(ctx, cypher, map[string]any{
				paramName:    values[start:end],
				"account_id": query.AccountID,
			})
			if err != nil {
				return fmt.Errorf("lookup cloud resources (%s): %w", paramName, err)
			}
			for _, rec := range rows {
				res := decodeResolvedResource(rec)
				if res.UID != "" {
					byUID[res.UID] = res
				}
			}
		}
		return nil
	}

	if err := runBatch(lookupResourcesByARNsCypher, "arns", query.ARNs); err != nil {
		return nil, err
	}
	if err := runBatch(lookupResourcesByIDsCypher, "resource_ids", query.ResourceIDs); err != nil {
		return nil, err
	}
	if err := runBatch(lookupResourcesByUIDsCypher, "uids", query.UIDs); err != nil {
		return nil, err
	}

	out := make([]ResolvedResource, 0, len(byUID))
	for _, res := range byUID {
		out = append(out, res)
	}
	return out, nil
}

func decodeResolvedResource(rec map[string]any) ResolvedResource {
	str := func(k string) string {
		v, _ := rec[k].(string)
		return strings.TrimSpace(v)
	}
	return ResolvedResource{
		UID:          str("uid"),
		ARN:          str("arn"),
		ResourceID:   str("resource_id"),
		ResourceType: str("resource_type"),
		AccountID:    str("account_id"),
		ScopeID:      str("scope_id"),
	}
}
