// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

type decodedFinding struct {
	env     facts.Envelope
	payload securityfindingv1.CloudSecurityFinding
}

// ComputeUID derives the deterministic :CloudSecurityFinding UID partitioning
// AWS regional/account feeds cleanly while keeping distinct tenant scopes
// strictly isolated.
func ComputeUID(scopeID, accountID, region, dedupKey string) string {
	normAcct := strings.TrimSpace(accountID)
	normRegion := strings.ToLower(strings.TrimSpace(region))
	normDedup := strings.TrimSpace(dedupKey)
	var partition string
	if acct, _, _, ok := cloudjoin.ParseAWSScopeID(scopeID); ok && acct != "" {
		partition = "aws:" + normAcct + ":" + normRegion
	} else {
		partition = "scope:" + strings.TrimSpace(scopeID) + ":" + normAcct + ":" + normRegion
	}
	digest := facts.StableID(cloud.SecurityFindingFactKind, map[string]any{
		"partition": partition,
		"dedup_key": normDedup,
	})
	return cloud.SecurityFindingFactKind + ":" + digest
}

func decodeFindingEnvelopes(scopeID string, envelopes []facts.Envelope) ([]decodedFinding, []factdecode.QuarantinedFact, error) {
	scopeAcct, _, _, scopeIsAWS := cloudjoin.ParseAWSScopeID(scopeID)
	var decoded []decodedFinding
	var quarantined []factdecode.QuarantinedFact
	for _, env := range envelopes {
		if env.FactKind != cloud.SecurityFindingFactKind {
			continue
		}
		payload, err := schemadecode.DecodeCloudSecurityFinding(env)
		if err != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}
		if scopeIsAWS && strings.TrimSpace(payload.AccountID) != scopeAcct {
			quarantined = append(quarantined, factdecode.QuarantinedFact{
				FactID:         env.FactID,
				FactKind:       env.FactKind,
				Field:          "account_id",
				Classification: factschema.ClassificationInputInvalid,
			})
			continue
		}
		decoded = append(decoded, decodedFinding{env: env, payload: payload})
	}
	return decoded, quarantined, nil
}

func collectSourceServices(items []decodedFinding) []string {
	seen := make(map[string]struct{})
	for _, item := range items {
		svc := strings.ToLower(strings.TrimSpace(item.payload.SourceService))
		if svc != "" {
			seen[svc] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for svc := range seen {
		out = append(out, svc)
	}
	sort.Strings(out)
	return out
}

func buildResourceQueriesByAccount(items []decodedFinding) map[string]ResourceQuery {
	type accSets struct {
		arns map[string]struct{}
		ids  map[string]struct{}
		uids map[string]struct{}
	}
	byAcct := make(map[string]*accSets)
	for _, item := range items {
		if !strings.EqualFold(item.payload.RecordState, securityfindingv1.RecordStateActive) {
			continue
		}
		acct := strings.TrimSpace(item.payload.AccountID)
		if acct == "" {
			continue
		}
		s := byAcct[acct]
		if s == nil {
			s = &accSets{
				arns: make(map[string]struct{}),
				ids:  make(map[string]struct{}),
				uids: make(map[string]struct{}),
			}
			byAcct[acct] = s
		}
		for _, res := range item.payload.AffectedResources {
			if res.ResourceARN != nil {
				if arn := strings.TrimSpace(*res.ResourceARN); arn != "" {
					s.arns[arn] = struct{}{}
				}
			}
			if res.ResourceID != nil {
				if id := strings.TrimSpace(*res.ResourceID); id != "" {
					s.ids[id] = struct{}{}
					s.uids[id] = struct{}{}
				}
			}
			for _, rawAnchor := range res.CorrelationAnchors {
				anchor := strings.TrimSpace(rawAnchor)
				if anchor == "" {
					continue
				}
				if strings.HasPrefix(anchor, "arn:") {
					s.arns[anchor] = struct{}{}
				} else {
					s.ids[anchor] = struct{}{}
					s.uids[anchor] = struct{}{}
				}
			}
		}
	}

	out := make(map[string]ResourceQuery, len(byAcct))
	for acct, s := range byAcct {
		arns := sortedStringKeys(s.arns)
		ids := sortedStringKeys(s.ids)
		uids := sortedStringKeys(s.uids)
		if len(arns) == 0 && len(ids) == 0 && len(uids) == 0 {
			continue
		}
		out[acct] = ResourceQuery{
			AccountID:   acct,
			ARNs:        arns,
			ResourceIDs: ids,
			UIDs:        uids,
		}
	}
	return out
}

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
		if !sharesScopePartition(r.ScopeID, intentScopeID) {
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

func sharesScopePartition(resourceScopeID, intentScopeID string) bool {
	resScope := strings.TrimSpace(resourceScopeID)
	intentScope := strings.TrimSpace(intentScopeID)
	if intAcct, _, _, intAWS := cloudjoin.ParseAWSScopeID(intentScope); intAWS && intAcct != "" {
		if resScope == "" || resScope == intentScope {
			return true
		}
		if resAcct, _, _, resAWS := cloudjoin.ParseAWSScopeID(resScope); resAWS {
			return resAcct == intAcct
		}
		return false
	}
	return intentScope != "" && resScope == intentScope
}

func resolveAffectedEdges(
	items []securityfindingv1.AffectedResource,
	idx accountResourceIndex,
) ([]secfinding.ResourceEdge, int) {
	seenUID := make(map[string]struct{})
	var edges []secfinding.ResourceEdge
	var unresolved int

	for _, item := range items {
		res, resolved := resolveSingleAffectedResource(item, idx)
		if !resolved {
			unresolved++
			continue
		}
		if _, dup := seenUID[res.UID]; dup {
			continue
		}
		seenUID[res.UID] = struct{}{}
		edges = append(edges, secfinding.ResourceEdge{
			ResourceUID:  res.UID,
			ResourceType: firstNonBlankStr(derefPtr(item.ResourceType), res.ResourceType),
			ResourceARN:  firstNonBlankStr(derefPtr(item.ResourceARN), res.ARN),
			ResourceID:   firstNonBlankStr(derefPtr(item.ResourceID), res.ResourceID),
		})
	}
	return edges, unresolved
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

func materializeBatchRows(
	scopeID string,
	generationID string,
	items []decodedFinding,
	resolvedByAccount map[string][]ResolvedResource,
) ([]secfinding.Row, map[string][]string, int, int, error) {
	byUID := make(map[string]map[string]secfinding.Contribution)
	orderedUIDs := make([]string, 0, len(items))
	activeUIDsBySource := make(map[string]map[string]struct{})
	indexesByAccount := make(map[string]accountResourceIndex)

	var matchedEdges, unresolvedAnchors int
	for _, item := range items {
		p := item.payload
		sourceService := strings.ToLower(strings.TrimSpace(p.SourceService))
		if _, ok := activeUIDsBySource[sourceService]; !ok {
			activeUIDsBySource[sourceService] = make(map[string]struct{})
		}
		if !strings.EqualFold(p.RecordState, securityfindingv1.RecordStateActive) {
			// ARCHIVED findings remain accounted in collectSourceServices so their
			// source_service retracts active nodes, while staying absent from activeUIDs.
			continue
		}

		uid := ComputeUID(scopeID, p.AccountID, p.Region, p.DedupKey)
		activeUIDsBySource[sourceService][uid] = struct{}{}

		acct := strings.TrimSpace(p.AccountID)
		idx, ok := indexesByAccount[acct]
		if !ok {
			idx = newAccountResourceIndex(resolvedByAccount[acct], scopeID, acct)
			indexesByAccount[acct] = idx
		}
		edges, unres := resolveAffectedEdges(p.AffectedResources, idx)
		matchedEdges += len(edges)
		unresolvedAnchors += unres

		var actionSummary *secfinding.ActionSummary
		if p.ActionSummary != nil {
			actionSummary = &secfinding.ActionSummary{
				ServiceName: p.ActionSummary.ServiceName,
				Operation:   p.ActionSummary.Operation,
				Direction:   p.ActionSummary.Direction,
				Protocol:    p.ActionSummary.Protocol,
				RemotePort:  p.ActionSummary.RemotePort,
				Domain:      p.ActionSummary.Domain,
				Blocked:     p.ActionSummary.Blocked,
			}
		}
		var actorSummary *secfinding.ActorSummary
		if p.ActorSummary != nil {
			actorSummary = &secfinding.ActorSummary{
				PrincipalARN:  p.ActorSummary.PrincipalARN,
				PrincipalType: p.ActorSummary.PrincipalType,
				AccessKeyID:   p.ActorSummary.AccessKeyID,
				RemoteIP:      p.ActorSummary.RemoteIP,
				RemoteASN:     p.ActorSummary.RemoteASN,
				RemoteCountry: p.ActorSummary.RemoteCountry,
				UserAgent:     p.ActorSummary.UserAgent,
			}
		}

		contrib := secfinding.Contribution{
			ScopeID:               scopeID,
			SourceService:         sourceService,
			GenerationID:          generationID,
			Provider:              strings.ToLower(strings.TrimSpace(p.Provider)),
			AccountID:             acct,
			Region:                strings.TrimSpace(p.Region),
			FindingID:             strings.TrimSpace(p.FindingID),
			DedupKey:              strings.TrimSpace(p.DedupKey),
			FindingType:           strings.TrimSpace(p.FindingType),
			SeverityLabel:         strings.ToUpper(strings.TrimSpace(p.SeverityLabel)),
			RecordState:           strings.ToUpper(strings.TrimSpace(p.RecordState)),
			CollectorInstanceID:   p.CollectorInstanceID,
			ProductName:           p.ProductName,
			FindingARN:            p.FindingARN,
			DetectorID:            p.DetectorID,
			Category:              p.Category,
			Title:                 p.Title,
			SeverityScore:         p.SeverityScore,
			WorkflowStatus:        p.WorkflowStatus,
			FirstSeenAt:           p.FirstSeenAt,
			LastSeenAt:            p.LastSeenAt,
			EventCount:            p.EventCount,
			ActionType:            p.ActionType,
			ActionSummary:         actionSummary,
			ActorSummary:          actorSummary,
			AffectedResourceEdges: edges,
			ConsoleURL:            p.ConsoleURL,
		}

		bucket, exists := byUID[uid]
		if !exists {
			bucket = make(map[string]secfinding.Contribution, 2)
			byUID[uid] = bucket
			orderedUIDs = append(orderedUIDs, uid)
		}
		bucket[secfinding.ContributionKey(scopeID, sourceService)] = contrib
	}

	sort.Strings(orderedUIDs)
	rows := make([]secfinding.Row, 0, len(orderedUIDs))
	for _, uid := range orderedUIDs {
		merged, err := secfinding.MergeContributions(uid, nil, byUID[uid])
		if err != nil {
			return nil, nil, 0, 0, err
		}
		rows = append(rows, merged)
	}
	activeUIDs := make(map[string][]string, len(activeUIDsBySource))
	for svc, set := range activeUIDsBySource {
		activeUIDs[svc] = sortedStringKeys(set)
	}
	return rows, activeUIDs, matchedEdges, unresolvedAnchors, nil
}

func sortedStringKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func derefPtr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func firstNonBlankStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}
