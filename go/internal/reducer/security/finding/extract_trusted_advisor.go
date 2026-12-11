// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

type decodedTACheck struct {
	env     facts.Envelope
	payload securityfindingv1.CloudTrustedAdvisorCheck
}

type decodedTAResource struct {
	env     facts.Envelope
	payload securityfindingv1.CloudTrustedAdvisorResource
}

// ComputeTrustedAdvisorCheckUID derives the deterministic :TrustedAdvisorCheck
// UID keyed on canonical (scope_id, provider, dedup_key) matching the Postgres
// PK so feeds sharing dedup_key within a scope coalesce regardless of optional
// region while keeping distinct scopes strictly isolated.
func ComputeTrustedAdvisorCheckUID(scopeID, provider, dedupKey string) string {
	digest := facts.StableID(cloud.TrustedAdvisorCheckFactKind, map[string]any{
		"scope_id":  strings.TrimSpace(scopeID),
		"provider":  strings.ToLower(strings.TrimSpace(provider)),
		"dedup_key": strings.TrimSpace(dedupKey),
	})
	return cloud.TrustedAdvisorCheckFactKind + ":" + digest
}

func decodeTrustedAdvisorEnvelopes(
	scopeID string,
	envelopes []facts.Envelope,
) ([]decodedTACheck, []decodedTAResource, []factdecode.QuarantinedFact, error) {
	scopeAcct, _, _, scopeIsAWS := cloudjoin.ParseAWSScopeID(scopeID)
	var checks []decodedTACheck
	var resources []decodedTAResource
	var quarantined []factdecode.QuarantinedFact

	for _, env := range envelopes {
		switch env.FactKind {
		case cloud.TrustedAdvisorCheckFactKind:
			payload, err := schemadecode.DecodeCloudTrustedAdvisorCheck(env)
			if err != nil {
				q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, nil, fatal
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
			checks = append(checks, decodedTACheck{env: env, payload: payload})
		case cloud.TrustedAdvisorResourceFactKind:
			payload, err := schemadecode.DecodeCloudTrustedAdvisorResource(env)
			if err != nil {
				q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, nil, fatal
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
			resources = append(resources, decodedTAResource{env: env, payload: payload})
		}
	}
	return checks, resources, quarantined, nil
}

func collectTrustedAdvisorResourceAnchors(items []decodedTAResource, byAcct map[string]*resourceAnchorSets) {
	for _, item := range items {
		p := item.payload
		if !isFlaggedTrustedAdvisorResource(p) {
			continue
		}
		acct := strings.TrimSpace(p.AccountID)
		if acct == "" {
			continue
		}
		s := ensureAnchorSet(byAcct, acct)
		if p.ResourceARN != nil {
			if arn := strings.TrimSpace(*p.ResourceARN); arn != "" {
				s.arns[arn] = struct{}{}
			}
		}
		if p.TargetResourceID != nil {
			if id := strings.TrimSpace(*p.TargetResourceID); id != "" {
				s.ids[id] = struct{}{}
				s.uids[id] = struct{}{}
			}
		}
		if rid := strings.TrimSpace(p.ResourceID); rid != "" {
			s.ids[rid] = struct{}{}
			s.uids[rid] = struct{}{}
		}
		for _, rawAnchor := range p.CorrelationAnchors {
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

func collectTrustedAdvisorDedupKeysByAccount(checks []decodedTACheck, resources []decodedTAResource) map[string][]string {
	sets := make(map[string]map[string]struct{})
	add := func(acct, dk string) {
		acct = strings.TrimSpace(acct)
		dk = strings.TrimSpace(dk)
		if acct == "" || dk == "" {
			return
		}
		if sets[acct] == nil {
			sets[acct] = make(map[string]struct{})
		}
		sets[acct][dk] = struct{}{}
	}
	for _, item := range checks {
		add(item.payload.AccountID, item.payload.DedupKey)
	}
	for _, item := range resources {
		add(item.payload.AccountID, item.payload.DedupKey)
	}
	out := make(map[string][]string, len(sets))
	for acct, s := range sets {
		out[acct] = sortedStringKeys(s)
	}
	return out
}

func isFlaggedTrustedAdvisorResource(p securityfindingv1.CloudTrustedAdvisorResource) bool {
	if p.IsExcluded != nil && *p.IsExcluded {
		return false
	}
	status := strings.ToUpper(strings.TrimSpace(p.Status))
	return status == securityfindingv1.TrustedAdvisorStatusError || status == securityfindingv1.TrustedAdvisorStatusWarning
}

func buildTrustedAdvisorResourceRows(
	scopeID string,
	generationID string,
	resources []decodedTAResource,
	resolvedByAccount map[string][]ResolvedResource,
	shIndex securityHubDedupIndex,
	fence generationFence,
) (map[string][]secfinding.ResourceEdge, map[string]string, []cloudposture.TrustedAdvisorResourceRow, int, int) {
	indexesByAccount := make(map[string]accountResourceIndex)
	edgesByCheckKey := make(map[string][]secfinding.ResourceEdge)
	shUIDsByCheckKey := make(map[string]map[string]struct{})
	resByDedup := make(map[string]cloudposture.TrustedAdvisorResourceRow, len(resources))
	var matchedEdges, unresolvedAnchors int

	for _, item := range resources {
		p := item.payload
		provider := strings.ToLower(strings.TrimSpace(p.Provider))
		acct := strings.TrimSpace(p.AccountID)
		region := derefPtr(p.Region)
		checkID := strings.TrimSpace(p.CheckID)
		dedupKey := strings.TrimSpace(p.DedupKey)
		status := strings.ToUpper(strings.TrimSpace(p.Status))
		isExcluded := p.IsExcluded != nil && *p.IsExcluded

		if isFlaggedTrustedAdvisorResource(p) {
			checkKey := acct + "|" + checkID
			if shUID := shIndex.lookup(acct, region, dedupKey); shUID != "" {
				if shUIDsByCheckKey[checkKey] == nil {
					shUIDsByCheckKey[checkKey] = make(map[string]struct{})
				}
				shUIDsByCheckKey[checkKey][shUID] = struct{}{}
			}
			idx, ok := indexesByAccount[acct]
			if !ok {
				idx = newAccountResourceIndex(resolvedByAccount[acct], scopeID, acct)
				indexesByAccount[acct] = idx
			}
			targetID := firstNonBlankStr(derefPtr(p.TargetResourceID), p.ResourceID)
			affected := securityfindingv1.AffectedResource{
				ResourceType:       p.ResourceType,
				ResourceID:         &targetID,
				ResourceARN:        p.ResourceARN,
				CorrelationAnchors: p.CorrelationAnchors,
			}
			if res, resolved := resolveSingleAffectedResource(affected, idx); resolved {
				edgesByCheckKey[checkKey] = append(edgesByCheckKey[checkKey], secfinding.ResourceEdge{
					ResourceUID:  res.UID,
					ResourceType: firstNonBlankStr(derefPtr(p.ResourceType), res.ResourceType),
					ResourceARN:  firstNonBlankStr(derefPtr(p.ResourceARN), res.ARN),
					ResourceID:   firstNonBlankStr(targetID, res.ResourceID),
				})
				matchedEdges++
			} else {
				unresolvedAnchors++
			}
		}

		observedAt := resolveEnvelopeObservedTime(item.env.ObservedAt, fence.observedAt)
		pgRow := cloudposture.TrustedAdvisorResourceRow{
			ScopeID:            scopeID,
			Provider:           provider,
			DedupKey:           dedupKey,
			AccountID:          acct,
			Region:             region,
			CheckID:            checkID,
			RecommendationARN:  derefPtr(p.RecommendationARN),
			ResourceID:         strings.TrimSpace(p.ResourceID),
			TargetResourceID:   derefPtr(p.TargetResourceID),
			ResourceType:       derefPtr(p.ResourceType),
			ResourceARN:        derefPtr(p.ResourceARN),
			Status:             status,
			Source:             strings.ToLower(derefPtr(p.Source)),
			AWSService:         derefPtr(p.AWSService),
			ExclusionStatus:    derefPtr(p.ExclusionStatus),
			IsExcluded:         isExcluded,
			CorrelationAnchors: slices.Clone(p.CorrelationAnchors),
			Metadata:           maps.Clone(p.Metadata),
			LastUpdatedAt:      parseOptionalRFC3339(p.LastUpdatedAt),
			GenerationID:       generationID,
			FencingToken:       fence.fencingToken,
			ObservedAt:         observedAt,
		}
		resKey := provider + "|" + dedupKey
		if prev, exists := resByDedup[resKey]; !exists || secfinding.TrustedAdvisorStatusRank(pgRow.Status) > secfinding.TrustedAdvisorStatusRank(prev.Status) {
			resByDedup[resKey] = pgRow
		}
	}

	resCanonicalByCheckKey := make(map[string]string, len(shUIDsByCheckKey))
	for ck, set := range shUIDsByCheckKey {
		sorted := sortedStringKeys(set)
		if len(sorted) > 0 {
			resCanonicalByCheckKey[ck] = sorted[0]
		}
	}

	pgResKeys := make([]string, 0, len(resByDedup))
	for k := range resByDedup {
		pgResKeys = append(pgResKeys, k)
	}
	sort.Strings(pgResKeys)
	pgResources := make([]cloudposture.TrustedAdvisorResourceRow, 0, len(pgResKeys))
	for _, k := range pgResKeys {
		pgResources = append(pgResources, resByDedup[k])
	}
	return edgesByCheckKey, resCanonicalByCheckKey, pgResources, matchedEdges, unresolvedAnchors
}

func materializeTrustedAdvisorRows(
	scopeID string,
	generationID string,
	checks []decodedTACheck,
	resources []decodedTAResource,
	resolvedByAccount map[string][]ResolvedResource,
	shIndex securityHubDedupIndex,
	fence generationFence,
) (graphRows []secfinding.TrustedAdvisorCheckRow, pgChecks []cloudposture.TrustedAdvisorCheckRow, pgResources []cloudposture.TrustedAdvisorResourceRow, matchedEdges int, unresolvedAnchors int) {
	if len(checks) == 0 && len(resources) == 0 {
		return nil, nil, nil, 0, 0
	}

	edgesByCheckKey, resCanonicalByCheckKey, pgResources, matchedEdges, unresolvedAnchors := buildTrustedAdvisorResourceRows(
		scopeID, generationID, resources, resolvedByAccount, shIndex, fence,
	)

	bucketsByUID := make(map[string][]secfinding.TrustedAdvisorCheckRow, len(checks))
	obsByUID := make(map[string]time.Time, len(checks))
	orderedUIDs := make([]string, 0, len(checks))

	for _, item := range checks {
		p := item.payload
		provider := strings.ToLower(strings.TrimSpace(p.Provider))
		acct := strings.TrimSpace(p.AccountID)
		region := derefPtr(p.Region)
		checkID := strings.TrimSpace(p.CheckID)
		dedupKey := strings.TrimSpace(p.DedupKey)
		source := strings.ToLower(strings.TrimSpace(p.Source))
		uid := ComputeTrustedAdvisorCheckUID(scopeID, provider, dedupKey)

		checkKey := acct + "|" + checkID
		canonicalFindingUID := shIndex.lookup(acct, region, dedupKey)
		if canonicalFindingUID == "" {
			canonicalFindingUID = resCanonicalByCheckKey[checkKey]
		}
		dedupWithSH := canonicalFindingUID != ""

		row := secfinding.TrustedAdvisorCheckRow{
			UID:                            uid,
			ScopeID:                        scopeID,
			GenerationID:                   generationID,
			Provider:                       provider,
			AccountID:                      acct,
			Region:                         region,
			CheckID:                        checkID,
			DedupKey:                       dedupKey,
			RecommendationARN:              p.RecommendationARN,
			Name:                           strings.TrimSpace(p.Name),
			Status:                         strings.ToUpper(strings.TrimSpace(p.Status)),
			Source:                         source,
			Sources:                        []string{source},
			AWSService:                     p.AWSService,
			Category:                       p.Category,
			Pillars:                        slices.Clone(p.Pillars),
			Description:                    p.Description,
			RecommendedAction:              p.RecommendedAction,
			ErrorCount:                     p.ErrorCount,
			WarningCount:                   p.WarningCount,
			OKCount:                        p.OKCount,
			SuppressedCount:                p.SuppressedCount,
			ConsoleURL:                     p.ConsoleURL,
			LastUpdatedAt:                  p.LastUpdatedAt,
			CollectorInstanceID:            p.CollectorInstanceID,
			CanonicalFindingUID:            canonicalFindingUID,
			DeduplicatedAgainstSecurityHub: dedupWithSH,
			AffectedResourceEdges:          edgesByCheckKey[checkKey],
		}

		if _, exists := bucketsByUID[uid]; !exists {
			orderedUIDs = append(orderedUIDs, uid)
		}
		bucketsByUID[uid] = append(bucketsByUID[uid], row)

		obs := resolveEnvelopeObservedTime(item.env.ObservedAt, fence.observedAt)
		if prev, ok := obsByUID[uid]; !ok || obs.After(prev) {
			obsByUID[uid] = obs
		}
	}

	sort.Strings(orderedUIDs)
	graphRows = make([]secfinding.TrustedAdvisorCheckRow, 0, len(orderedUIDs))
	pgChecks = make([]cloudposture.TrustedAdvisorCheckRow, 0, len(orderedUIDs))
	for _, uid := range orderedUIDs {
		merged := secfinding.MergeTrustedAdvisorChecks(bucketsByUID[uid])
		graphRows = append(graphRows, merged)
		pgChecks = append(pgChecks, cloudposture.TrustedAdvisorCheckRow{
			ScopeID:           scopeID,
			Provider:          merged.Provider,
			DedupKey:          merged.DedupKey,
			AccountID:         merged.AccountID,
			Region:            merged.Region,
			CheckID:           merged.CheckID,
			RecommendationARN: derefPtr(merged.RecommendationARN),
			Name:              merged.Name,
			Status:            merged.Status,
			Source:            merged.Source,
			AWSService:        derefPtr(merged.AWSService),
			Category:          derefPtr(merged.Category),
			Pillars:           slices.Clone(merged.Pillars),
			Description:       derefPtr(merged.Description),
			RecommendedAction: derefPtr(merged.RecommendedAction),
			ErrorCount:        merged.ErrorCount,
			WarningCount:      merged.WarningCount,
			OKCount:           merged.OKCount,
			SuppressedCount:   merged.SuppressedCount,
			ConsoleURL:        derefPtr(merged.ConsoleURL),
			LastUpdatedAt:     parseOptionalRFC3339(merged.LastUpdatedAt),
			GenerationID:      generationID,
			FencingToken:      fence.fencingToken,
			ObservedAt:        obsByUID[uid],
		})
	}
	return graphRows, pgChecks, pgResources, matchedEdges, unresolvedAnchors
}
