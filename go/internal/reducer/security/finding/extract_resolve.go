// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"slices"
	"sort"
	"strings"

	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

type accountResourceIndex struct {
	byARN        map[string][]ResolvedResource
	byUID        map[string]ResolvedResource
	byResourceID map[string][]ResolvedResource
}

func newAccountResourceIndex(resources []ResolvedResource, intentScopeID, findingAccountID string) accountResourceIndex {
	idx := accountResourceIndex{
		byARN:        make(map[string][]ResolvedResource),
		byUID:        make(map[string]ResolvedResource),
		byResourceID: make(map[string][]ResolvedResource),
	}
	seenUID := make(map[string]struct{})
	for _, r := range resources {
		if r.UID == "" || strings.TrimSpace(r.AccountID) != strings.TrimSpace(findingAccountID) {
			continue
		}
		if !sharesScopePartition(r.ScopeID, intentScopeID, findingAccountID) {
			continue
		}
		if _, dup := seenUID[r.UID]; dup {
			continue
		}
		seenUID[r.UID] = struct{}{}
		idx.byUID[r.UID] = r
		if r.ARN != "" {
			idx.byARN[r.ARN] = append(idx.byARN[r.ARN], r)
		}
		if r.ResourceID != "" {
			idx.byResourceID[r.ResourceID] = append(idx.byResourceID[r.ResourceID], r)
		}
	}
	return idx
}

func sharesScopePartition(resourceScopeID, intentScopeID, findingAccountID string) bool {
	resScope := strings.TrimSpace(resourceScopeID)
	intentScope := strings.TrimSpace(intentScopeID)
	if intAcct, _, _, intAWS := cloudjoin.ParseAWSScopeID(intentScope); intAWS && intAcct != "" {
		if resScope == "" || resScope == intentScope {
			return true
		}
		findingAcct := strings.TrimSpace(findingAccountID)
		if findingAcct == "" {
			return false
		}
		if resAcct, _, _, resAWS := cloudjoin.ParseAWSScopeID(resScope); resAWS {
			return resAcct == findingAcct
		}
		return false
	}
	return intentScope != "" && resScope == intentScope
}

func resolveAffectedEdges(
	items []securityfindingv1.AffectedResource,
	idx accountResourceIndex,
	imgIdx containerImageIndex,
) ([]secfinding.ResourceEdge, []secfinding.ImageEdge, int) {
	seenUID := make(map[string]struct{})
	seenImg := make(map[string]struct{})
	var edges []secfinding.ResourceEdge
	var imgEdges []secfinding.ImageEdge
	var unresolved int

	for _, item := range items {
		normDigest := ""
		imgResolved := false
		if item.ImageDigest != nil && strings.TrimSpace(*item.ImageDigest) != "" {
			if d, valid := secfinding.NormalizeSHA256Digest(*item.ImageDigest); valid {
				normDigest = d
				if edge, ok := resolveContainerImageByDigest(d, derefPtr(item.RepositoryName), derefPtr(item.Platform), item.ImageTags, imgIdx); ok {
					imgResolved = true
					key := edge.ImageDigest + "|" + edge.ImageUID
					if _, dup := seenImg[key]; !dup {
						seenImg[key] = struct{}{}
						imgEdges = append(imgEdges, edge)
					}
				} else {
					unresolved++
				}
			} else {
				unresolved++
			}
		}

		res, resolved := resolveSingleAffectedResource(item, idx)
		if !resolved {
			if !imgResolved {
				unresolved++
			}
			continue
		}
		if _, dup := seenUID[res.UID]; dup {
			continue
		}
		seenUID[res.UID] = struct{}{}
		edges = append(edges, secfinding.ResourceEdge{
			ResourceUID:    res.UID,
			ResourceType:   firstNonBlankStr(derefPtr(item.ResourceType), res.ResourceType),
			ResourceARN:    firstNonBlankStr(derefPtr(item.ResourceARN), res.ARN),
			ResourceID:     firstNonBlankStr(derefPtr(item.ResourceID), res.ResourceID),
			Platform:       derefPtr(item.Platform),
			ImageDigest:    normDigest,
			ImageTags:      slices.Clone(item.ImageTags),
			RepositoryName: derefPtr(item.RepositoryName),
		})
	}
	return edges, imgEdges, unresolved
}

func resolveSingleAffectedResource(item securityfindingv1.AffectedResource, idx accountResourceIndex) (ResolvedResource, bool) {
	if item.ResourceARN != nil {
		if arn := strings.TrimSpace(*item.ResourceARN); arn != "" {
			matches := idx.byARN[arn]
			if len(matches) == 1 {
				return matches[0], true
			}
			if len(matches) > 1 {
				return ResolvedResource{}, false
			}
		}
	}
	for _, rawAnchor := range item.CorrelationAnchors {
		anchor := strings.TrimSpace(rawAnchor)
		if anchor == "" {
			continue
		}
		if strings.HasPrefix(anchor, "arn:") {
			matches := idx.byARN[anchor]
			if len(matches) == 1 {
				return matches[0], true
			}
			if len(matches) > 1 {
				return ResolvedResource{}, false
			}
		}
		if res, ok := idx.byUID[anchor]; ok {
			return res, true
		}
	}
	if item.ResourceID != nil {
		if id := strings.TrimSpace(*item.ResourceID); id != "" {
			if res, ok := idx.byUID[id]; ok {
				return res, true
			}
			matches := idx.byResourceID[id]
			if len(matches) == 1 {
				return matches[0], true
			}
			if len(matches) > 1 {
				return ResolvedResource{}, false
			}
		}
	}
	for _, rawAnchor := range item.CorrelationAnchors {
		anchor := strings.TrimSpace(rawAnchor)
		if anchor == "" || strings.HasPrefix(anchor, "arn:") {
			continue
		}
		matches := idx.byResourceID[anchor]
		if len(matches) == 1 {
			return matches[0], true
		}
		if len(matches) > 1 {
			return ResolvedResource{}, false
		}
	}
	return ResolvedResource{}, false
}

func firstAffectedPlatformAndDigest(items []securityfindingv1.AffectedResource) (*string, *string) {
	var platform, digest *string
	for _, item := range items {
		if platform == nil && item.Platform != nil {
			if s := strings.TrimSpace(*item.Platform); s != "" {
				platform = &s
			}
		}
		if digest == nil && item.ImageDigest != nil {
			if d, ok := secfinding.NormalizeSHA256Digest(*item.ImageDigest); ok {
				digest = &d
			}
		}
	}
	return platform, digest
}

type securityHubDedupCandidate struct {
	uid    string
	region string
}

type securityHubDedupIndex struct {
	byKey map[string][]securityHubDedupCandidate
}

func buildSecurityHubDedupIndex(
	findingRows []secfinding.Row,
	existingByAccount map[string][]ResolvedSecurityHubFinding,
) securityHubDedupIndex {
	// Keyed by account_id + "|" + dedup_key -> deterministically sorted candidates.
	byKeyUID := make(map[string]map[string]securityHubDedupCandidate)
	add := func(acct, dk, uid, region string) {
		acct = strings.TrimSpace(acct)
		dk = strings.TrimSpace(dk)
		uid = strings.TrimSpace(uid)
		region = strings.ToLower(strings.TrimSpace(region))
		if acct == "" || dk == "" || uid == "" {
			return
		}
		key := acct + "|" + dk
		bucket := byKeyUID[key]
		if bucket == nil {
			bucket = make(map[string]securityHubDedupCandidate)
			byKeyUID[key] = bucket
		}
		if prev, exists := bucket[uid]; !exists || (prev.region == "" && region != "") {
			bucket[uid] = securityHubDedupCandidate{uid: uid, region: region}
		}
	}
	for _, row := range findingRows {
		if !isSecurityHubFindingRow(row) {
			continue
		}
		add(row.AccountID, row.DedupKey, row.UID, row.Region)
	}
	for acct, items := range existingByAccount {
		for _, item := range items {
			add(acct, item.DedupKey, item.UID, item.Region)
		}
	}
	out := make(map[string][]securityHubDedupCandidate, len(byKeyUID))
	for key, bucket := range byKeyUID {
		uids := make([]string, 0, len(bucket))
		for uid := range bucket {
			uids = append(uids, uid)
		}
		sort.Strings(uids)
		cands := make([]securityHubDedupCandidate, 0, len(uids))
		for _, uid := range uids {
			cands = append(cands, bucket[uid])
		}
		out[key] = cands
	}
	return securityHubDedupIndex{byKey: out}
}

func (idx securityHubDedupIndex) lookup(accountID, region, dedupKey string) string {
	acct := strings.TrimSpace(accountID)
	dk := strings.TrimSpace(dedupKey)
	if acct == "" || dk == "" {
		return ""
	}
	cands := idx.byKey[acct+"|"+dk]
	if len(cands) == 0 {
		return ""
	}
	normRegion := strings.ToLower(strings.TrimSpace(region))
	if normRegion == "" {
		return cands[0].uid
	}
	for _, c := range cands {
		if c.region == normRegion {
			return c.uid
		}
	}
	for _, c := range cands {
		if c.region == "" {
			return c.uid
		}
	}
	return ""
}

func isSecurityHubFindingRow(row secfinding.Row) bool {
	if strings.EqualFold(strings.TrimSpace(row.SourceService), "securityhub") {
		return true
	}
	for _, s := range row.SourceServices {
		if strings.EqualFold(strings.TrimSpace(s), "securityhub") {
			return true
		}
	}
	return false
}
