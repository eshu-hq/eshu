// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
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

type decodedPosture struct {
	env     facts.Envelope
	payload securityfindingv1.CloudResourceVulnerabilityPosture
}

// ComputePostureUID derives the deterministic :ResourceVulnerabilityPosture
// UID keyed by (scope_id, provider, source_service, account_id, region,
// resource_type, resource_id).
func ComputePostureUID(scopeID, provider, sourceService, accountID, region, resourceType, resourceID string) string {
	digest := facts.StableID(cloud.ResourceVulnerabilityPostureFactKind, map[string]any{
		"scope_id":       strings.TrimSpace(scopeID),
		"provider":       strings.ToLower(strings.TrimSpace(provider)),
		"source_service": strings.ToLower(strings.TrimSpace(sourceService)),
		"account_id":     strings.TrimSpace(accountID),
		"region":         strings.ToLower(strings.TrimSpace(region)),
		"resource_type":  strings.TrimSpace(resourceType),
		"resource_id":    strings.TrimSpace(resourceID),
	})
	return cloud.ResourceVulnerabilityPostureFactKind + ":" + digest
}

func decodePostureEnvelopes(scopeID string, envelopes []facts.Envelope) ([]decodedPosture, []factdecode.QuarantinedFact, error) {
	scopeAcct, _, _, scopeIsAWS := cloudjoin.ParseAWSScopeID(scopeID)
	var decoded []decodedPosture
	var quarantined []factdecode.QuarantinedFact
	for _, env := range envelopes {
		if env.FactKind != cloud.ResourceVulnerabilityPostureFactKind {
			continue
		}
		payload, err := schemadecode.DecodeCloudResourceVulnerabilityPosture(env)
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
		decoded = append(decoded, decodedPosture{env: env, payload: payload})
	}
	return decoded, quarantined, nil
}

type containerImageIndex struct {
	byDigest map[string][]ResolvedContainerImage
	hasProbe bool
}

func newContainerImageIndex(images []ResolvedContainerImage, hasProbe bool) containerImageIndex {
	byDigest := make(map[string][]ResolvedContainerImage, len(images))
	seen := make(map[string]struct{}, len(images))
	for _, img := range images {
		digest := strings.ToLower(strings.TrimSpace(img.Digest))
		uid := strings.TrimSpace(img.UID)
		if digest == "" || uid == "" {
			continue
		}
		key := digest + "|" + uid
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		byDigest[digest] = append(byDigest[digest], ResolvedContainerImage{
			UID:          uid,
			Digest:       digest,
			RepositoryID: strings.TrimSpace(img.RepositoryID),
		})
	}
	return containerImageIndex{byDigest: byDigest, hasProbe: hasProbe}
}

func resolveContainerImageByDigest(
	rawDigest string,
	repoName string,
	platform string,
	imageTags []string,
	idx containerImageIndex,
) (secfinding.ImageEdge, bool) {
	digest, ok := secfinding.NormalizeSHA256Digest(rawDigest)
	if !ok {
		return secfinding.ImageEdge{}, false
	}
	if !idx.hasProbe {
		return secfinding.ImageEdge{}, false
	}
	matches := idx.byDigest[digest]
	if len(matches) == 0 {
		return secfinding.ImageEdge{}, false
	}
	if len(matches) == 1 {
		return secfinding.ImageEdge{
			ImageDigest:    digest,
			ImageUID:       matches[0].UID,
			Platform:       strings.TrimSpace(platform),
			RepositoryName: strings.TrimSpace(repoName),
			ImageTags:      slices.Clone(imageTags),
		}, true
	}
	normRepo := strings.ToLower(strings.TrimSpace(repoName))
	if normRepo == "" {
		return secfinding.ImageEdge{}, false
	}
	var filtered []ResolvedContainerImage
	for _, m := range matches {
		rid := strings.ToLower(strings.TrimSpace(m.RepositoryID))
		if rid == normRepo || strings.HasSuffix(rid, "/"+normRepo) {
			filtered = append(filtered, m)
		}
	}
	if len(filtered) != 1 {
		return secfinding.ImageEdge{}, false
	}
	return secfinding.ImageEdge{
		ImageDigest:    digest,
		ImageUID:       filtered[0].UID,
		Platform:       strings.TrimSpace(platform),
		RepositoryName: strings.TrimSpace(repoName),
		ImageTags:      slices.Clone(imageTags),
	}, true
}

func collectPostureImageDigests(items []decodedPosture, target map[string]struct{}) {
	for _, item := range items {
		if item.payload.ImageDigest != nil {
			if d, ok := secfinding.NormalizeSHA256Digest(*item.payload.ImageDigest); ok {
				target[d] = struct{}{}
			}
		}
	}
}

func collectPostureResourceAnchors(items []decodedPosture, byAcct map[string]*resourceAnchorSets) {
	for _, item := range items {
		p := item.payload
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
		if rid := strings.TrimSpace(p.ResourceID); rid != "" {
			s.ids[rid] = struct{}{}
			s.uids[rid] = struct{}{}
		}
	}
}

func materializePostureRows(
	scopeID string,
	generationID string,
	items []decodedPosture,
	resolvedByAccount map[string][]ResolvedResource,
	imgIdx containerImageIndex,
	fence generationFence,
) (graphRows []secfinding.PostureRow, pgRows []cloudposture.PostureRow, snapRows []cloudposture.SnapshotRow, matchedEdges int, unresolvedAnchors int) {
	if len(items) == 0 {
		return nil, nil, nil, 0, 0
	}
	indexesByAccount := make(map[string]accountResourceIndex)
	graphByUID := make(map[string]secfinding.PostureRow, len(items))
	pgByUID := make(map[string]cloudposture.PostureRow, len(items))
	snapByUID := make(map[string]cloudposture.SnapshotRow, len(items))
	orderedUIDs := make([]string, 0, len(items))

	for _, item := range items {
		p := item.payload
		provider := strings.ToLower(strings.TrimSpace(p.Provider))
		sourceService := strings.ToLower(strings.TrimSpace(p.SourceService))
		acct := strings.TrimSpace(p.AccountID)
		region := strings.TrimSpace(p.Region)
		resType := strings.TrimSpace(p.ResourceType)
		resID := strings.TrimSpace(p.ResourceID)
		uid := ComputePostureUID(scopeID, provider, sourceService, acct, region, resType, resID)

		idx, ok := indexesByAccount[acct]
		if !ok {
			idx = newAccountResourceIndex(resolvedByAccount[acct], scopeID, acct)
			indexesByAccount[acct] = idx
		}

		var resEdges []secfinding.ResourceEdge
		var imgEdges []secfinding.ImageEdge

		normDigest := ""
		var normDigestPtr *string
		if p.ImageDigest != nil && strings.TrimSpace(*p.ImageDigest) != "" {
			if d, valid := secfinding.NormalizeSHA256Digest(*p.ImageDigest); valid {
				normDigest = d
				normDigestPtr = &d
				if edge, resolved := resolveContainerImageByDigest(d, derefPtr(p.RepositoryName), derefPtr(p.Platform), p.ImageTags, imgIdx); resolved {
					imgEdges = append(imgEdges, edge)
					matchedEdges++
				} else {
					unresolvedAnchors++
				}
			} else {
				unresolvedAnchors++
			}
		}

		resTypeCopy := resType
		resIDCopy := resID
		affected := securityfindingv1.AffectedResource{
			ResourceType:   &resTypeCopy,
			ResourceID:     &resIDCopy,
			ResourceARN:    p.ResourceARN,
			Platform:       p.Platform,
			ImageDigest:    normDigestPtr,
			ImageTags:      p.ImageTags,
			RepositoryName: p.RepositoryName,
		}
		if res, resolved := resolveSingleAffectedResource(affected, idx); resolved {
			resEdges = append(resEdges, secfinding.ResourceEdge{
				ResourceUID:    res.UID,
				ResourceType:   firstNonBlankStr(resType, res.ResourceType),
				ResourceARN:    firstNonBlankStr(derefPtr(p.ResourceARN), res.ARN),
				ResourceID:     firstNonBlankStr(resID, res.ResourceID),
				Platform:       derefPtr(p.Platform),
				ImageDigest:    normDigest,
				ImageTags:      slices.Clone(p.ImageTags),
				RepositoryName: derefPtr(p.RepositoryName),
			})
			matchedEdges++
		} else if len(imgEdges) == 0 {
			unresolvedAnchors++
		}

		if _, exists := graphByUID[uid]; !exists {
			orderedUIDs = append(orderedUIDs, uid)
		}
		graphByUID[uid] = secfinding.PostureRow{
			UID:                            uid,
			ScopeID:                        scopeID,
			GenerationID:                   generationID,
			Provider:                       provider,
			SourceService:                  sourceService,
			AccountID:                      acct,
			Region:                         region,
			ResourceType:                   resType,
			ResourceID:                     resID,
			ResourceARN:                    p.ResourceARN,
			ImageDigest:                    normDigestPtr,
			ImageTags:                      slices.Clone(p.ImageTags),
			RepositoryName:                 p.RepositoryName,
			Platform:                       p.Platform,
			ScanStatus:                     strings.ToUpper(strings.TrimSpace(p.ScanStatus)),
			ScanStatusReason:               p.ScanStatusReason,
			Truncated:                      p.Truncated,
			CriticalCount:                  p.CriticalCount,
			HighCount:                      p.HighCount,
			MediumCount:                    p.MediumCount,
			LowCount:                       p.LowCount,
			InformationalCount:             p.InformationalCount,
			TotalFindingsCount:             p.TotalFindingsCount,
			PublicExploitCount:             p.PublicExploitCount,
			CriticalWithExploitAndFixCount: p.CriticalWithExploitAndFixCount,
			FixOSUpdate:                    p.FixOSUpdate,
			FixKernelReboot:                p.FixKernelReboot,
			FixAppDep:                      p.FixAppDep,
			NoFixYet:                       p.NoFixYet,
			LastScannedAt:                  p.LastScannedAt,
			ObservedAt:                     p.ObservedAt,
			CollectorInstanceID:            p.CollectorInstanceID,
			AffectedResourceEdges:          resEdges,
			AffectedImageEdges:             imgEdges,
		}

		pgRow, snapRow := buildPostureStoreAndSnapshotRows(scopeID, generationID, provider, sourceService, acct, region, resType, resID, normDigest, p, item.env.ObservedAt, fence)
		pgByUID[uid] = pgRow
		snapByUID[uid] = snapRow
	}

	sort.Strings(orderedUIDs)
	graphRows = make([]secfinding.PostureRow, 0, len(orderedUIDs))
	pgRows = make([]cloudposture.PostureRow, 0, len(orderedUIDs))
	snapRows = make([]cloudposture.SnapshotRow, 0, len(orderedUIDs))
	for _, uid := range orderedUIDs {
		graphRows = append(graphRows, graphByUID[uid])
		pgRows = append(pgRows, pgByUID[uid])
		snapRows = append(snapRows, snapByUID[uid])
	}
	return graphRows, pgRows, snapRows, matchedEdges, unresolvedAnchors
}

func buildPostureStoreAndSnapshotRows(
	scopeID, generationID, provider, sourceService, acct, region, resType, resID, normDigest string,
	p securityfindingv1.CloudResourceVulnerabilityPosture,
	envObserved time.Time,
	fence generationFence,
) (cloudposture.PostureRow, cloudposture.SnapshotRow) {
	observedAt := resolveEnvelopeObservedTime(envObserved, fence.observedAt)
	lastScanned := parseOptionalRFC3339(p.LastScannedAt)
	isTruncated := p.Truncated != nil && *p.Truncated
	scanStatus := strings.ToUpper(strings.TrimSpace(p.ScanStatus))
	pgRow := cloudposture.PostureRow{
		ScopeID:                        scopeID,
		Provider:                       provider,
		SourceService:                  sourceService,
		AccountID:                      acct,
		Region:                         region,
		ResourceType:                   resType,
		ResourceID:                     resID,
		GenerationID:                   generationID,
		FencingToken:                   fence.fencingToken,
		ResourceARN:                    derefPtr(p.ResourceARN),
		ImageDigest:                    normDigest,
		ImageTags:                      slices.Clone(p.ImageTags),
		RepositoryName:                 derefPtr(p.RepositoryName),
		Platform:                       derefPtr(p.Platform),
		ScanStatus:                     scanStatus,
		ScanStatusReason:               derefPtr(p.ScanStatusReason),
		Truncated:                      isTruncated,
		CriticalCount:                  p.CriticalCount,
		HighCount:                      p.HighCount,
		MediumCount:                    p.MediumCount,
		LowCount:                       p.LowCount,
		InformationalCount:             p.InformationalCount,
		TotalFindingsCount:             p.TotalFindingsCount,
		PublicExploitCount:             p.PublicExploitCount,
		CriticalWithExploitAndFixCount: p.CriticalWithExploitAndFixCount,
		FixOSUpdate:                    p.FixOSUpdate,
		FixKernelReboot:                p.FixKernelReboot,
		FixAppDep:                      p.FixAppDep,
		NoFixYet:                       p.NoFixYet,
		LastScannedAt:                  lastScanned,
		ObservedAt:                     observedAt,
	}
	snapRow := cloudposture.SnapshotRow{
		ScopeID:        scopeID,
		SnapshotDate:   observedAt.UTC().Truncate(24 * time.Hour),
		Provider:       provider,
		SourceService:  sourceService,
		AccountID:      acct,
		Region:         region,
		ResourceType:   resType,
		ResourceID:     resID,
		FindingKey:     "posture_summary",
		ScanStatus:     scanStatus,
		Truncated:      isTruncated,
		ResourceActive: true,
		Platform:       derefPtr(p.Platform),
		ImageDigest:    normDigest,
		GenerationID:   generationID,
		LastScannedAt:  lastScanned,
		CapturedAt:     observedAt,
	}
	return pgRow, snapRow
}

func resolveEnvelopeObservedTime(envObserved, fallback time.Time) time.Time {
	if !envObserved.IsZero() {
		return envObserved.UTC()
	}
	return fallback.UTC()
}

func parseOptionalRFC3339(raw *string) *time.Time {
	if raw == nil {
		return nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return nil
	}
	utc := t.UTC()
	return &utc
}
