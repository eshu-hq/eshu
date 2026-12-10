// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func buildAnchorLookupKeys(trimmedSelectors []string) ([]string, map[string][]string) {
	lookupKeys := make([]string, 0, len(trimmedSelectors))
	seen := make(map[string]struct{}, len(trimmedSelectors))
	targetByKey := make(map[string][]string, len(trimmedSelectors))

	addKey := func(key, sel string) {
		if key == "" {
			return
		}
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			lookupKeys = append(lookupKeys, key)
		}
		if !slices.Contains(targetByKey[key], sel) {
			targetByKey[key] = append(targetByKey[key], sel)
		}
	}

	for _, sel := range trimmedSelectors {
		addKey(sel, sel)
		if looksLikeOCIRegistryPath(sel) {
			addKey("oci-registry://"+sel, sel)
		}
	}
	return lookupKeys, targetByKey
}

func looksLikeOCIRegistryPath(sel string) bool {
	if strings.Contains(sel, "://") || strings.HasPrefix(sel, "arn:") {
		return false
	}
	slash := strings.IndexByte(sel, '/')
	if slash <= 0 || slash >= len(sel)-1 {
		return false
	}
	host := sel[:slash]
	return strings.Contains(host, ".") || strings.Contains(host, ":")
}

func decodeAnchoredResources(
	rows []map[string]any,
	targetByKey map[string][]string,
) (map[string][]anchoredResource, []string, []string) {
	bySelector := make(map[string][]anchoredResource)
	seenPerSel := make(map[string]map[string]struct{})
	cloudUIDSet := make(map[string]struct{})
	ociUIDSet := make(map[string]struct{})

	for _, row := range rows {
		matchedKey := querycontract.StringVal(row, "matched_selector")
		label := querycontract.StringVal(row, "node_label")
		uid := querycontract.StringVal(row, "uid")
		if matchedKey == "" || label == "" || uid == "" {
			continue
		}
		res := anchoredResource{
			meta: ResourceMetadata{
				UID:          uid,
				Label:        label,
				ResourceType: querycontract.StringVal(row, "resource_type"),
				Name:         querycontract.StringVal(row, "name"),
				ARN:          querycontract.StringVal(row, "arn"),
				ResourceID:   querycontract.StringVal(row, "resource_id"),
				AccountID:    querycontract.StringVal(row, "account_id"),
				Region:       querycontract.StringVal(row, "region"),
			},
			owningRepoID: querycontract.StringVal(row, "owning_repo_id"),
		}
		physKey := label + "\x00" + uid
		for _, sel := range targetByKey[matchedKey] {
			if seenPerSel[sel] == nil {
				seenPerSel[sel] = make(map[string]struct{})
			}
			if _, dup := seenPerSel[sel][physKey]; dup {
				continue
			}
			seenPerSel[sel][physKey] = struct{}{}
			bySelector[sel] = append(bySelector[sel], res)
		}
		if label == "OciRegistryRepository" {
			ociUIDSet[uid] = struct{}{}
		} else {
			cloudUIDSet[uid] = struct{}{}
		}
	}

	return bySelector, sortedKeys(cloudUIDSet), sortedKeys(ociUIDSet)
}

func decodeProvenanceClaims(
	rows []map[string]any,
	access querycontract.RepositoryAccessFilter,
) map[string][]ownershipClaim {
	byResource := make(map[string][]ownershipClaim)
	for _, row := range rows {
		uid := querycontract.StringVal(row, "resource_uid")
		label := querycontract.StringVal(row, "resource_label")
		repoID := querycontract.StringVal(row, "repository_id")
		if uid == "" || repoID == "" {
			continue
		}
		// Apply scoped personal-token grant filter BEFORE ambiguity evaluation
		// and BEFORE CODEOWNERS / service-catalog hydration.
		if access.Scoped() && !access.AllowsRepositoryID(repoID) {
			continue
		}
		if label == "" {
			label = "CloudResource"
		}
		tierRank := querycontract.IntVal(row, "tier_rank")
		if tierRank == 0 {
			tierRank = tierDerived
		}
		confidence := querycontract.StringVal(row, "confidence")
		if confidence == "" {
			if tierRank < tierDerived {
				confidence = ConfidenceExact
			} else {
				confidence = ConfidenceDerived
			}
		}
		matchBasis := querycontract.StringVal(row, "match_basis")
		if matchBasis == "" && confidence == ConfidenceDerived {
			matchBasis = MatchBasisDerivedOwnedBy
		}
		physKey := label + "\x00" + uid
		byResource[physKey] = append(byResource[physKey], ownershipClaim{
			tierRank:       tierRank,
			matchBasis:     matchBasis,
			confidence:     confidence,
			repositoryID:   repoID,
			repoSlug:       querycontract.StringVal(row, "repo_slug"),
			repositoryName: querycontract.StringVal(row, "repository_name"),
			remoteURL:      querycontract.StringVal(row, "remote_url"),
			evidenceKinds:  decodeStringList(row["evidence_kinds"]),
		})
	}
	return byResource
}

func resolveRepoSlug(explicitSlug, remoteURL string) string {
	if trimmed := strings.TrimSpace(explicitSlug); trimmed != "" {
		return trimmed
	}
	return deriveSlugFromRemoteURL(remoteURL)
}

func deriveSlugFromRemoteURL(remoteURL string) string {
	raw := strings.TrimSpace(remoteURL)
	if raw == "" {
		return ""
	}
	raw = strings.TrimSuffix(raw, ".git")
	raw = strings.TrimSuffix(raw, "/")
	if idx := strings.Index(raw, "://"); idx >= 0 {
		rest := raw[idx+3:]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 && slash < len(rest)-1 {
			return strings.Trim(rest[slash+1:], "/")
		}
		return ""
	}
	if colon := strings.IndexByte(raw, ':'); colon > 0 && colon < len(raw)-1 && !strings.Contains(raw[:colon], "/") {
		return strings.Trim(raw[colon+1:], "/")
	}
	return ""
}

func decodeStringList(raw any) []string {
	if raw == nil {
		return nil
	}
	switch typed := raw.(type) {
	case []string:
		return normalizeStrings(typed)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return normalizeStrings(out)
	default:
		return nil
	}
}

func normalizeStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, val := range values {
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil
	}
	slices.Sort(out)
	return out
}

func sortedKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}
