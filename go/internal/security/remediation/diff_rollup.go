// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package remediation

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

type lapseWarningKey struct {
	accountID  string
	region     string
	resourceID string
	scope      string
	reason     string
}

type diffAccumulator struct {
	totals      DiffCounts
	byAccount   map[string]*AccountRollup
	byResType   map[string]*ResourceTypeRollup
	bySeverity  map[string]*SeverityRollup
	accountMeta map[string]cloudposture.AccountMetadataRow
	deltas      []FindingDelta
	warnings    map[lapseWarningKey]*ScanLapseWarning
	truncSet    map[string]struct{}
}

func newDiffAccumulator(accounts []cloudposture.AccountMetadataRow) *diffAccumulator {
	meta := make(map[string]cloudposture.AccountMetadataRow, len(accounts))
	for _, a := range accounts {
		id := strings.TrimSpace(a.AccountID)
		if id != "" {
			meta[id] = a
		}
	}
	return &diffAccumulator{
		byAccount:   make(map[string]*AccountRollup),
		byResType:   make(map[string]*ResourceTypeRollup),
		bySeverity:  make(map[string]*SeverityRollup),
		accountMeta: meta,
		warnings:    make(map[lapseWarningKey]*ScanLapseWarning),
		truncSet:    make(map[string]struct{}),
	}
}

func (a *diffAccumulator) addTruncation(reason string) {
	a.truncSet[reason] = struct{}{}
}

func (a *diffAccumulator) accountBucket(accountID string) *AccountRollup {
	r, ok := a.byAccount[accountID]
	if !ok {
		m := a.accountMeta[accountID]
		r = &AccountRollup{
			AccountID:    accountID,
			AccountAlias: strings.TrimSpace(m.Alias),
			Environment:  strings.TrimSpace(m.Environment),
		}
		a.byAccount[accountID] = r
	}
	return r
}

func (a *diffAccumulator) resourceTypeBucket(rt string) *ResourceTypeRollup {
	if rt == "" {
		rt = "UNKNOWN"
	}
	r, ok := a.byResType[rt]
	if !ok {
		r = &ResourceTypeRollup{ResourceType: rt}
		a.byResType[rt] = r
	}
	return r
}

func (a *diffAccumulator) severityBucket(sev string) *SeverityRollup {
	sev = normalizeSeverity(sev)
	r, ok := a.bySeverity[sev]
	if !ok {
		r = &SeverityRollup{Severity: sev}
		a.bySeverity[sev] = r
	}
	return r
}

func (a *diffAccumulator) recordUnchanged(f normalizedFinding) {
	applyUnchanged(&a.totals)
	applyUnchanged(&a.accountBucket(f.id.AccountID).Counts)
	applyUnchanged(&a.resourceTypeBucket(f.id.ResourceType).Counts)
	applyUnchanged(&a.severityBucket(f.severity).Counts)
}

func applyUnchanged(c *DiffCounts) {
	c.BaselineCount++
	c.CurrentCount++
	c.UnchangedCount++
}

func (a *diffAccumulator) recordDelta(d FindingDelta) {
	a.deltas = append(a.deltas, d)
	acct := a.accountBucket(d.Identity.AccountID)
	rt := a.resourceTypeBucket(d.Identity.ResourceType)
	sev := a.severityBucket(d.Severity)

	applyDelta(&a.totals, d.Classification)
	applyDelta(&acct.Counts, d.Classification)
	applyDelta(&rt.Counts, d.Classification)
	applyDelta(&sev.Counts, d.Classification)

	if d.Classification == DeltaClosedScanStopped {
		acct.ScanLapsed = true
		a.recordScanLapseWarning(d)
	}
}

func applyDelta(c *DiffCounts, class DeltaClassification) {
	switch class {
	case DeltaPatchedOnActive:
		c.BaselineCount++
		c.PatchedOnActiveCount++
		c.RemediatedCount++
	case DeltaClosedReplacedOrRetired:
		c.BaselineCount++
		c.ClosedReplacedOrRetiredCount++
		c.RemediatedCount++
	case DeltaClosedScanStopped:
		// CRITICAL INVARIANT: never increment RemediatedCount.
		c.BaselineCount++
		c.ClosedScanStoppedUnverifiedCount++
	case DeltaNewlyIntroduced:
		c.CurrentCount++
		c.NewlyIntroducedCount++
	}
}

func (a *diffAccumulator) recordScanLapseWarning(d FindingDelta) {
	scope := fmt.Sprintf("%s/%s/%s", d.Identity.Provider, d.Identity.SourceService, d.Identity.Region)
	if d.Identity.ResourceType != "" {
		scope = fmt.Sprintf("%s/%s", scope, d.Identity.ResourceType)
	}
	resID := d.Identity.ResourceID
	if d.Reason == "no_active_scanner_coverage_in_scope" {
		resID = ""
	}
	key := lapseWarningKey{
		accountID:  d.Identity.AccountID,
		region:     d.Identity.Region,
		resourceID: resID,
		scope:      scope,
		reason:     d.Reason,
	}
	w, ok := a.warnings[key]
	if !ok {
		w = &ScanLapseWarning{
			AccountID:     d.Identity.AccountID,
			Region:        d.Identity.Region,
			ResourceID:    resID,
			Scope:         scope,
			ScanStatus:    d.ScanStatus,
			Reason:        d.Reason,
			LastScannedAt: cloneTimePtr(d.LastScannedAt),
		}
		a.warnings[key] = w
	} else {
		if d.LastScannedAt != nil && (w.LastScannedAt == nil || d.LastScannedAt.After(*w.LastScannedAt)) {
			w.LastScannedAt = cloneTimePtr(d.LastScannedAt)
		}
		if d.ScanStatus != "" && d.ScanStatus != w.ScanStatus {
			if w.ScanStatus == "" || w.ScanStatus == "ACTIVE" || (d.ScanStatus != "ACTIVE" && d.ScanStatus < w.ScanStatus) {
				w.ScanStatus = d.ScanStatus
			}
		}
	}
	w.AffectedFindingsCount++
}

func computeVerifiedRate(c *DiffCounts) {
	if c.BaselineCount <= 0 {
		c.VerifiedRemediationRate = 0
		return
	}
	c.VerifiedRemediationRate = (float64(c.RemediatedCount) / float64(c.BaselineCount)) * 100.0
}

func (a *diffAccumulator) finalize() DiffResult {
	computeVerifiedRate(&a.totals)

	accounts := make([]AccountRollup, 0, len(a.byAccount))
	for _, r := range a.byAccount {
		computeVerifiedRate(&r.Counts)
		accounts = append(accounts, *r)
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].AccountID < accounts[j].AccountID })

	resTypes := make([]ResourceTypeRollup, 0, len(a.byResType))
	for _, r := range a.byResType {
		computeVerifiedRate(&r.Counts)
		resTypes = append(resTypes, *r)
	}
	sort.Slice(resTypes, func(i, j int) bool { return resTypes[i].ResourceType < resTypes[j].ResourceType })

	severities := make([]SeverityRollup, 0, len(a.bySeverity))
	for _, r := range a.bySeverity {
		computeVerifiedRate(&r.Counts)
		severities = append(severities, *r)
	}
	sort.Slice(severities, func(i, j int) bool {
		oi, oj := severityOrder(severities[i].Severity), severityOrder(severities[j].Severity)
		if oi != oj {
			return oi < oj
		}
		return severities[i].Severity < severities[j].Severity
	})

	sortDeltas(a.deltas)
	warnings := sortScanLapseWarnings(a.warnings)
	truncReasons := slices.Sorted(maps.Keys(a.truncSet))

	return DiffResult{
		Totals:            a.totals,
		ByAccount:         accounts,
		ByResourceType:    resTypes,
		BySeverity:        severities,
		Deltas:            a.deltas,
		ScanLapseWarnings: warnings,
		Truncated:         len(truncReasons) > 0,
		TruncationReasons: truncReasons,
	}
}

func sortScanLapseWarnings(m map[lapseWarningKey]*ScanLapseWarning) []ScanLapseWarning {
	warnings := make([]ScanLapseWarning, 0, len(m))
	for _, w := range m {
		warnings = append(warnings, *w)
	}
	sort.Slice(warnings, func(i, j int) bool {
		wi, wj := warnings[i], warnings[j]
		if wi.AccountID != wj.AccountID {
			return wi.AccountID < wj.AccountID
		}
		if wi.Region != wj.Region {
			return wi.Region < wj.Region
		}
		if wi.ResourceID != wj.ResourceID {
			return wi.ResourceID < wj.ResourceID
		}
		if wi.Scope != wj.Scope {
			return wi.Scope < wj.Scope
		}
		return wi.Reason < wj.Reason
	})
	return warnings
}

func sortDeltas(deltas []FindingDelta) {
	sort.Slice(deltas, func(i, j int) bool {
		a, b := deltas[i], deltas[j]
		if a.Classification != b.Classification {
			return a.Classification < b.Classification
		}
		if sa, sb := severityOrder(a.Severity), severityOrder(b.Severity); sa != sb {
			return sa < sb
		}
		return compareFindingIdentity(a.Identity, b.Identity) < 0
	})
}

func compareFindingIdentity(a, b FindingIdentity) int {
	pairs := [][2]string{
		{a.AccountID, b.AccountID},
		{a.Region, b.Region},
		{a.ResourceType, b.ResourceType},
		{a.ResourceID, b.ResourceID},
		{a.CVEID, b.CVEID},
		{a.PackageName, b.PackageName},
		{a.FindingKey, b.FindingKey},
		{a.Provider, b.Provider},
		{a.SourceService, b.SourceService},
	}
	for _, p := range pairs {
		if p[0] < p[1] {
			return -1
		}
		if p[0] > p[1] {
			return 1
		}
	}
	return 0
}

func normalizeFindingIdentity(provider, sourceService, accountID, region, resourceType, resourceID, cveID, pkgName, findingKey string) FindingIdentity {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		p = "aws"
	}
	svc := strings.ToLower(strings.TrimSpace(sourceService))
	if svc == "" {
		svc = "inspector2"
	}
	return FindingIdentity{
		Provider:      p,
		SourceService: svc,
		AccountID:     strings.TrimSpace(accountID),
		Region:        strings.ToLower(strings.TrimSpace(region)),
		ResourceType:  strings.ToUpper(strings.TrimSpace(resourceType)),
		ResourceID:    strings.TrimSpace(resourceID),
		CVEID:         strings.ToUpper(strings.TrimSpace(cveID)),
		PackageName:   strings.TrimSpace(pkgName),
		FindingKey:    strings.TrimSpace(findingKey),
	}
}

func normalizeResourceKey(provider, sourceService, accountID, region, resourceType, resourceID string) resourceKey {
	id := normalizeFindingIdentity(provider, sourceService, accountID, region, resourceType, resourceID, "", "", "")
	return resourceKey{
		provider:      id.Provider,
		sourceService: id.SourceService,
		accountID:     id.AccountID,
		region:        id.Region,
		resourceType:  id.ResourceType,
		resourceID:    id.ResourceID,
	}
}

func normalizeScanStatus(s string) string {
	v := strings.ToUpper(strings.TrimSpace(s))
	if v == "" {
		return "UNKNOWN"
	}
	return v
}

func normalizeSeverity(s string) string {
	v := strings.ToUpper(strings.TrimSpace(s))
	if v == "" {
		return "UNKNOWN"
	}
	return v
}

func severityOrder(sev string) int {
	switch normalizeSeverity(sev) {
	case "CRITICAL":
		return 0
	case "HIGH":
		return 1
	case "MEDIUM":
		return 2
	case "LOW":
		return 3
	case "INFORMATIONAL":
		return 4
	default:
		return 5
	}
}

func sortedFindingKeys(m map[FindingIdentity]normalizedFinding) []FindingIdentity {
	if len(m) == 0 {
		return nil
	}
	keys := make([]FindingIdentity, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return compareFindingIdentity(keys[i], keys[j]) < 0
	})
	return keys
}

func cloneTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
