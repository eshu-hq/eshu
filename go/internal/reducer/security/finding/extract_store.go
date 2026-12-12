// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

type affectedStoreFields struct {
	resType   string
	resID     string
	resARN    string
	imgDigest string
	repoName  string
	platform  string
	imgTags   []string
}

func extractAffectedStoreFields(items []securityfindingv1.AffectedResource) affectedStoreFields {
	var out affectedStoreFields
	for _, item := range items {
		if out.resType == "" {
			out.resType = derefPtr(item.ResourceType)
		}
		if out.resID == "" {
			out.resID = firstNonBlankStr(derefPtr(item.ResourceID), derefPtr(item.ResourceARN))
		}
		if out.resARN == "" {
			out.resARN = derefPtr(item.ResourceARN)
		}
		if out.repoName == "" {
			out.repoName = derefPtr(item.RepositoryName)
		}
		if out.platform == "" {
			out.platform = derefPtr(item.Platform)
		}
		if len(out.imgTags) == 0 && len(item.ImageTags) > 0 {
			out.imgTags = slices.Clone(item.ImageTags)
		}
		if out.imgDigest == "" && item.ImageDigest != nil {
			if d, ok := secfinding.NormalizeSHA256Digest(*item.ImageDigest); ok {
				out.imgDigest = d
			}
		}
	}
	return out
}

func recordStateRank(state string) int {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case securityfindingv1.RecordStateActive:
		return 3
	case "SUPPRESSED":
		return 2
	case securityfindingv1.RecordStateArchived:
		return 1
	default:
		return 0
	}
}

func coalesceFindingStoreRow(prev, next cloudposture.FindingRow) cloudposture.FindingRow {
	merged := prev
	if secfinding.SeverityRank(next.SeverityLabel) > secfinding.SeverityRank(merged.SeverityLabel) {
		merged.SeverityLabel = next.SeverityLabel
	}
	if next.SeverityScore != nil && (merged.SeverityScore == nil || *next.SeverityScore > *merged.SeverityScore) {
		v := *next.SeverityScore
		merged.SeverityScore = &v
	}
	if recordStateRank(next.RecordState) > recordStateRank(merged.RecordState) {
		merged.RecordState = next.RecordState
	}
	if next.ArchivedCount > merged.ArchivedCount {
		merged.ArchivedCount = next.ArchivedCount
	}
	if next.EPSSScore != nil && (merged.EPSSScore == nil || *next.EPSSScore > *merged.EPSSScore) {
		v := *next.EPSSScore
		merged.EPSSScore = &v
	}
	if next.FixAvailable != nil && (merged.FixAvailable == nil || (*next.FixAvailable && !*merged.FixAvailable)) {
		v := *next.FixAvailable
		merged.FixAvailable = &v
	}
	if next.ExploitAvailable != nil && (merged.ExploitAvailable == nil || (*next.ExploitAvailable && !*merged.ExploitAvailable)) {
		v := *next.ExploitAvailable
		merged.ExploitAvailable = &v
	}
	merged.FindingID = firstNonBlankStr(merged.FindingID, next.FindingID)
	merged.FindingType = firstNonBlankStr(merged.FindingType, next.FindingType)
	merged.Title = firstNonBlankStr(merged.Title, next.Title)
	merged.ResourceType = firstNonBlankStr(merged.ResourceType, next.ResourceType)
	merged.ResourceID = firstNonBlankStr(merged.ResourceID, next.ResourceID)
	merged.ResourceARN = firstNonBlankStr(merged.ResourceARN, next.ResourceARN)
	merged.ImageDigest = firstNonBlankStr(merged.ImageDigest, next.ImageDigest)
	merged.RepositoryName = firstNonBlankStr(merged.RepositoryName, next.RepositoryName)
	merged.Platform = firstNonBlankStr(merged.Platform, next.Platform)
	merged.CVEID = firstNonBlankStr(merged.CVEID, next.CVEID)
	merged.PackageName = firstNonBlankStr(merged.PackageName, next.PackageName)
	merged.InstalledVersion = firstNonBlankStr(merged.InstalledVersion, next.InstalledVersion)
	merged.FixedVersion = firstNonBlankStr(merged.FixedVersion, next.FixedVersion)
	merged.RemediationAction = firstNonBlankStr(merged.RemediationAction, next.RemediationAction)
	if len(merged.ImageTags) == 0 && len(next.ImageTags) > 0 {
		merged.ImageTags = slices.Clone(next.ImageTags)
	}
	if next.FirstSeenAt != nil && (merged.FirstSeenAt == nil || next.FirstSeenAt.Before(*merged.FirstSeenAt)) {
		t := *next.FirstSeenAt
		merged.FirstSeenAt = &t
	}
	if next.LastSeenAt != nil && (merged.LastSeenAt == nil || next.LastSeenAt.After(*merged.LastSeenAt)) {
		t := *next.LastSeenAt
		merged.LastSeenAt = &t
	}
	if next.FencingToken > merged.FencingToken {
		merged.FencingToken = next.FencingToken
	}
	if next.ObservedAt.After(merged.ObservedAt) {
		merged.ObservedAt = next.ObservedAt
	}
	return merged
}

// findingPruneSources returns the source services a finding store write may
// prune, so Postgres drops findings for the same services the graph retraction
// covers (eshu-hq/eshu#12543). It is nil, the whole scope, for an unsliced or
// multi-service scope. A dedicated scope gets a non-nil list: the services the
// generation observed, plus the slice's own service on a finding-service slice,
// under the legacy inspector token too. It mirrors collectServicesToRetract.
// The list may be empty, which prunes nothing, but it is never nil.
func (c batchServiceCoverage) findingPruneSources() []string {
	if c.serviceSlice == "" {
		return nil
	}
	sources := make(map[string]struct{}, len(c.observedFindingServices)+2)
	maps.Copy(sources, c.observedFindingServices)
	if isFindingServiceSlice(c.serviceSlice) {
		sources[c.serviceSlice] = struct{}{}
		if serviceMatchesSlice("inspector", c.serviceSlice) {
			sources["inspector"] = struct{}{}
		}
	}
	return sortedStringKeys(sources)
}

func buildFindingStoreRows(
	scopeID string,
	generationID string,
	items []decodedFinding,
	fence generationFence,
) ([]cloudposture.FindingRow, []cloudposture.SnapshotRow) {
	if len(items) == 0 {
		return nil, nil
	}
	byKey := make(map[string]cloudposture.FindingRow, len(items))
	vulnByKey := make(map[string]bool, len(items))

	for _, item := range items {
		p := item.payload
		provider := strings.ToLower(strings.TrimSpace(p.Provider))
		sourceService := strings.ToLower(strings.TrimSpace(p.SourceService))
		dedupKey := strings.TrimSpace(p.DedupKey)
		acct := strings.TrimSpace(p.AccountID)
		region := strings.TrimSpace(p.Region)
		severity := strings.ToUpper(strings.TrimSpace(p.SeverityLabel))
		recordState := strings.ToUpper(strings.TrimSpace(p.RecordState))

		aff := extractAffectedStoreFields(p.AffectedResources)

		var archivedCount int64
		if p.ArchivedCount != nil {
			archivedCount = *p.ArchivedCount
		}
		observedAt := resolveEnvelopeObservedTime(item.env.ObservedAt, fence.observedAt)

		row := cloudposture.FindingRow{
			ScopeID:           scopeID,
			Provider:          provider,
			SourceService:     sourceService,
			DedupKey:          dedupKey,
			FindingID:         strings.TrimSpace(p.FindingID),
			FindingType:       strings.TrimSpace(p.FindingType),
			Title:             derefPtr(p.Title),
			AccountID:         acct,
			Region:            region,
			ResourceType:      aff.resType,
			ResourceID:        aff.resID,
			ResourceARN:       aff.resARN,
			ImageDigest:       aff.imgDigest,
			ImageTags:         aff.imgTags,
			RepositoryName:    aff.repoName,
			Platform:          aff.platform,
			CVEID:             derefPtr(p.CVEID),
			PackageName:       derefPtr(p.PackageName),
			InstalledVersion:  derefPtr(p.InstalledVersion),
			FixedVersion:      derefPtr(p.FixedVersion),
			RemediationAction: derefPtr(p.RemediationAction),
			SeverityLabel:     severity,
			SeverityScore:     p.SeverityScore,
			FixAvailable:      p.FixAvailable,
			ExploitAvailable:  p.ExploitAvailable,
			EPSSScore:         p.EPSSScore,
			RecordState:       recordState,
			ArchivedCount:     archivedCount,
			FirstSeenAt:       parseOptionalRFC3339(p.FirstSeenAt),
			LastSeenAt:        parseOptionalRFC3339(p.LastSeenAt),
			GenerationID:      generationID,
			FencingToken:      fence.fencingToken,
			ObservedAt:        observedAt,
		}
		key := provider + "|" + sourceService + "|" + dedupKey
		if prev, exists := byKey[key]; exists {
			byKey[key] = coalesceFindingStoreRow(prev, row)
		} else {
			byKey[key] = row
		}
		if isVulnerabilityFinding(p) {
			vulnByKey[key] = true
		}
	}

	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	pgRows := make([]cloudposture.FindingRow, 0, len(keys))
	var snapRows []cloudposture.SnapshotRow
	for _, k := range keys {
		r := byKey[k]
		pgRows = append(pgRows, r)
		if strings.EqualFold(r.RecordState, securityfindingv1.RecordStateActive) &&
			vulnByKey[k] && r.ResourceType != "" && r.ResourceID != "" {
			snapRows = append(snapRows, cloudposture.SnapshotRow{
				ScopeID:          scopeID,
				SnapshotDate:     r.ObservedAt.UTC().Truncate(24 * time.Hour),
				Provider:         r.Provider,
				SourceService:    r.SourceService,
				AccountID:        r.AccountID,
				Region:           r.Region,
				ResourceType:     r.ResourceType,
				ResourceID:       r.ResourceID,
				CVEID:            r.CVEID,
				PackageName:      r.PackageName,
				FindingKey:       r.DedupKey,
				InstalledVersion: r.InstalledVersion,
				FixedVersion:     r.FixedVersion,
				ScanStatus:       securityfindingv1.ScanStatusActive,
				ResourceActive:   true,
				SeverityLabel:    r.SeverityLabel,
				FixAvailable:     r.FixAvailable,
				ExploitAvailable: r.ExploitAvailable,
				Platform:         r.Platform,
				ImageDigest:      r.ImageDigest,
				GenerationID:     generationID,
				CapturedAt:       r.ObservedAt,
			})
		}
	}
	return pgRows, snapRows
}

func isVulnerabilityFinding(p securityfindingv1.CloudSecurityFinding) bool {
	if derefPtr(p.CVEID) != "" {
		return true
	}
	if strings.EqualFold(derefPtr(p.Category), securityfindingv1.CategoryVulnerability) {
		return true
	}
	svc := strings.ToLower(strings.TrimSpace(p.SourceService))
	return svc == "inspector2" || svc == "inspector"
}
