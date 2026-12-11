// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

const defaultLookupBatchSize = 500

// GraphQueryRunner executes read-only graph queries for GraphResourceLookup.
// Declared locally so this package never imports storage/cypher directly.
type GraphQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

// ResourceQuery specifies the bounded set of verified resource anchors
// extracted from active findings, posture, or Trusted Advisor facts for one
// cloud account.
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

// ResolvedContainerImage identifies one committed :ContainerImage node matched
// by exact indexed sha256: digest lookup.
type ResolvedContainerImage struct {
	UID          string
	Digest       string
	RepositoryID string
}

// ResolvedSecurityHubFinding identifies an existing Security Hub
// :CloudSecurityFinding node matched by indexed dedup_key lookup so Trusted
// Advisor checks can link canonically without duplicating findings.
type ResolvedSecurityHubFinding struct {
	UID       string
	DedupKey  string
	AccountID string
	Region    string
}

// ResourceLookup resolves candidate :CloudResource nodes for active findings
// without fabricating missing nodes.
type ResourceLookup interface {
	ResolveResources(ctx context.Context, query ResourceQuery) ([]ResolvedResource, error)
}

// ContainerImageLookup is an optional ResourceLookup capability that resolves
// existing :ContainerImage nodes by exact sha256: digest without fabricating
// placeholder nodes.
type ContainerImageLookup interface {
	ResolveContainerImagesByDigest(ctx context.Context, digests []string) ([]ResolvedContainerImage, error)
}

// SecurityHubFindingLookup is an optional ResourceLookup capability that probes
// existing Security Hub :CloudSecurityFinding nodes by indexed dedup_key for
// canonical Trusted Advisor deduplication.
type SecurityHubFindingLookup interface {
	ResolveSecurityHubFindingsByDedupKeys(ctx context.Context, accountID string, dedupKeys []string) ([]ResolvedSecurityHubFinding, error)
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

const lookupContainerImagesByDigestCypher = `UNWIND $digests AS target_digest
MATCH (img:ContainerImage {digest: target_digest})
RETURN img.uid AS uid,
       coalesce(img.digest, '') AS digest,
       coalesce(img.repository_id, '') AS repository_id`

const lookupSecurityHubFindingsByDedupKeysCypher = `UNWIND $dedup_keys AS target_key
MATCH (f:CloudSecurityFinding {dedup_key: target_key})
WHERE f.account_id = $account_id
  AND (f.source_service = 'securityhub' OR 'securityhub' IN coalesce(f.source_services, []))
RETURN f.uid AS uid,
       coalesce(f.dedup_key, '') AS dedup_key,
       coalesce(f.account_id, '') AS account_id,
       coalesce(f.region, '') AS region`

// GraphResourceLookup resolves existing :CloudResource, :ContainerImage, and
// :CloudSecurityFinding nodes from the canonical graph using strictly indexed
// anchors.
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

	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	out := make([]ResolvedResource, 0, len(uids))
	for _, uid := range uids {
		out = append(out, byUID[uid])
	}
	return out, nil
}

// ResolveContainerImagesByDigest resolves existing :ContainerImage nodes by
// exact indexed sha256: digest without fabricating placeholder nodes.
func (l GraphResourceLookup) ResolveContainerImagesByDigest(ctx context.Context, digests []string) ([]ResolvedContainerImage, error) {
	if l.Graph == nil || len(digests) == 0 {
		return nil, nil
	}
	byUID := make(map[string]ResolvedContainerImage)
	for start := 0; start < len(digests); start += defaultLookupBatchSize {
		end := min(start+defaultLookupBatchSize, len(digests))
		rows, err := l.Graph.Run(ctx, lookupContainerImagesByDigestCypher, map[string]any{
			"digests": digests[start:end],
		})
		if err != nil {
			return nil, fmt.Errorf("lookup container images by digest: %w", err)
		}
		for _, rec := range rows {
			uid, _ := rec["uid"].(string)
			digest, _ := rec["digest"].(string)
			repoID, _ := rec["repository_id"].(string)
			uid = strings.TrimSpace(uid)
			digest = strings.ToLower(strings.TrimSpace(digest))
			if uid != "" && digest != "" {
				byUID[uid] = ResolvedContainerImage{
					UID:          uid,
					Digest:       digest,
					RepositoryID: strings.TrimSpace(repoID),
				}
			}
		}
	}
	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	out := make([]ResolvedContainerImage, 0, len(uids))
	for _, uid := range uids {
		out = append(out, byUID[uid])
	}
	return out, nil
}

// ResolveSecurityHubFindingsByDedupKeys resolves existing Security Hub
// :CloudSecurityFinding nodes by indexed dedup_key within accountID.
func (l GraphResourceLookup) ResolveSecurityHubFindingsByDedupKeys(
	ctx context.Context,
	accountID string,
	dedupKeys []string,
) ([]ResolvedSecurityHubFinding, error) {
	acct := strings.TrimSpace(accountID)
	if l.Graph == nil || acct == "" || len(dedupKeys) == 0 {
		return nil, nil
	}
	byUID := make(map[string]ResolvedSecurityHubFinding)
	for start := 0; start < len(dedupKeys); start += defaultLookupBatchSize {
		end := min(start+defaultLookupBatchSize, len(dedupKeys))
		rows, err := l.Graph.Run(ctx, lookupSecurityHubFindingsByDedupKeysCypher, map[string]any{
			"account_id": acct,
			"dedup_keys": dedupKeys[start:end],
		})
		if err != nil {
			return nil, fmt.Errorf("lookup security hub findings by dedup_key: %w", err)
		}
		for _, rec := range rows {
			uid, _ := rec["uid"].(string)
			dk, _ := rec["dedup_key"].(string)
			region, _ := rec["region"].(string)
			uid = strings.TrimSpace(uid)
			dk = strings.TrimSpace(dk)
			if uid != "" && dk != "" {
				byUID[uid] = ResolvedSecurityHubFinding{
					UID:       uid,
					DedupKey:  dk,
					AccountID: acct,
					Region:    strings.TrimSpace(region),
				}
			}
		}
	}
	uids := make([]string, 0, len(byUID))
	for uid := range byUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	out := make([]ResolvedSecurityHubFinding, 0, len(uids))
	for _, uid := range uids {
		out = append(out, byUID[uid])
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
