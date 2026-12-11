// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"slices"
	"sort"
	"strings"
	"time"
)

// ImageEdge represents one verified :AFFECTS link to an existing
// :ContainerImage node matched by exact sha256: image digest.
type ImageEdge struct {
	ImageDigest    string   `json:"image_digest"`
	ImageUID       string   `json:"image_uid,omitempty"`
	Platform       string   `json:"platform,omitempty"`
	RepositoryName string   `json:"repository_name,omitempty"`
	ImageTags      []string `json:"image_tags,omitempty"`
}

// NormalizeSHA256Digest validates and normalizes an exact OCI sha256 digest
// ("sha256:" followed by 64 hexadecimal characters). Tag-only refs, empty
// strings, and non-sha256 digests return ("", false).
func NormalizeSHA256Digest(raw string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	const prefix = "sha256:"
	if !strings.HasPrefix(norm, prefix) {
		return "", false
	}
	hexPart := norm[len(prefix):]
	if len(hexPart) != 64 {
		return "", false
	}
	for i := 0; i < len(hexPart); i++ {
		c := hexPart[i]
		isDigit := c >= '0' && c <= '9'
		isHex := c >= 'a' && c <= 'f'
		if !isDigit && !isHex {
			return "", false
		}
	}
	return norm, true
}

// PreferredContributorForImage returns the highest-priority contributor
// asserting imageDigest (and optional imageUID), matching MergeContributions
// precedence.
func PreferredContributorForImage(contribs map[string]Contribution, imageDigest, imageUID string) (Contribution, bool) {
	targetDigest := strings.ToLower(strings.TrimSpace(imageDigest))
	targetUID := strings.TrimSpace(imageUID)
	if targetDigest == "" || len(contribs) == 0 {
		return Contribution{}, false
	}
	for _, k := range sortedContributionKeys(contribs) {
		c := contribs[k]
		for _, edge := range c.AffectedImageEdges {
			if strings.ToLower(strings.TrimSpace(edge.ImageDigest)) != targetDigest {
				continue
			}
			if targetUID != "" && strings.TrimSpace(edge.ImageUID) != "" && strings.TrimSpace(edge.ImageUID) != targetUID {
				continue
			}
			return c, true
		}
	}
	return Contribution{}, false
}

// PostureRow is the materialized :ResourceVulnerabilityPosture node payload and
// its verified :AFFECTS resource and container-image edges.
type PostureRow struct {
	UID                            string
	ScopeID                        string
	GenerationID                   string
	Provider                       string
	SourceService                  string
	AccountID                      string
	Region                         string
	ResourceType                   string
	ResourceID                     string
	ResourceARN                    *string
	ImageDigest                    *string
	ImageTags                      []string
	RepositoryName                 *string
	Platform                       *string
	ScanStatus                     string
	ScanStatusReason               *string
	Truncated                      *bool
	CriticalCount                  int64
	HighCount                      int64
	MediumCount                    int64
	LowCount                       int64
	InformationalCount             int64
	TotalFindingsCount             int64
	PublicExploitCount             int64
	CriticalWithExploitAndFixCount int64
	FixOSUpdate                    int64
	FixKernelReboot                int64
	FixAppDep                      int64
	NoFixYet                       int64
	LastScannedAt                  *string
	ObservedAt                     *string
	CollectorInstanceID            *string
	AffectedResourceEdges          []ResourceEdge
	AffectedImageEdges             []ImageEdge
}

// DetectorArchivedCount captures one deterministic (finding_type, count) pair
// for GuardDuty detector-level archived finding counts.
type DetectorArchivedCount struct {
	FindingType string `json:"finding_type"`
	Count       int64  `json:"count"`
}

// DetectorArchivedSummary carries detector-level archived finding metadata
// extracted from an aws_guardduty_detector fact so it is preserved on the
// detector's :CloudResource node even across zero-finding retractions.
type DetectorArchivedSummary struct {
	DetectorUID          string
	AccountID            string
	Region               string
	DetectorID           string
	ScopeID              string
	GenerationID         string
	FencingToken         int64
	ObservedAt           time.Time
	ArchivedFindingCount int64
	ArchivedCountsByType []DetectorArchivedCount
}

// DetectorArchivedSummaryObservedAtUnix returns a monotonic int64 UTC unix
// nanosecond timestamp for t, or 0 when t is zero.
func DetectorArchivedSummaryObservedAtUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UTC().UnixNano()
}

// DetectorArchivedSummarySupersedes reports whether candidate deterministically
// supersedes existing under monotonic (FencingToken, ObservedAt, GenerationID)
// ordering, with order-independent count tie-breakers when all three match.
func DetectorArchivedSummarySupersedes(candidate, existing DetectorArchivedSummary) bool {
	if candidate.FencingToken != existing.FencingToken {
		return candidate.FencingToken > existing.FencingToken
	}
	candObs := DetectorArchivedSummaryObservedAtUnix(candidate.ObservedAt)
	existObs := DetectorArchivedSummaryObservedAtUnix(existing.ObservedAt)
	if candObs != existObs {
		return candObs > existObs
	}
	candGen := strings.TrimSpace(candidate.GenerationID)
	existGen := strings.TrimSpace(existing.GenerationID)
	if candGen != existGen {
		return candGen > existGen
	}
	if candidate.ArchivedFindingCount != existing.ArchivedFindingCount {
		return candidate.ArchivedFindingCount > existing.ArchivedFindingCount
	}
	return len(candidate.ArchivedCountsByType) > len(existing.ArchivedCountsByType)
}

// DeduplicateDetectorArchivedSummaries collapses multiple summaries targeting
// the same DetectorUID to the deterministically newest summary under
// DetectorArchivedSummarySupersedes, returning rows sorted by DetectorUID.
func DeduplicateDetectorArchivedSummaries(rows []DetectorArchivedSummary) []DetectorArchivedSummary {
	if len(rows) == 0 {
		return nil
	}
	bestByUID := make(map[string]DetectorArchivedSummary, len(rows))
	for _, row := range rows {
		uid := strings.TrimSpace(row.DetectorUID)
		if uid == "" {
			continue
		}
		row.DetectorUID = uid
		existing, seen := bestByUID[uid]
		if !seen || DetectorArchivedSummarySupersedes(row, existing) {
			bestByUID[uid] = row
		}
	}
	if len(bestByUID) == 0 {
		return nil
	}
	uids := make([]string, 0, len(bestByUID))
	for uid := range bestByUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	out := make([]DetectorArchivedSummary, 0, len(uids))
	for _, uid := range uids {
		out = append(out, bestByUID[uid])
	}
	return out
}

// TrustedAdvisorCheckRow is the materialized :TrustedAdvisorCheck node payload
// and its verified :AFFECTS resource edges.
type TrustedAdvisorCheckRow struct {
	UID                            string
	ScopeID                        string
	GenerationID                   string
	Provider                       string
	AccountID                      string
	Region                         string
	CheckID                        string
	DedupKey                       string
	RecommendationARN              *string
	Name                           string
	Status                         string
	Source                         string
	Sources                        []string
	AWSService                     *string
	Category                       *string
	Pillars                        []string
	Description                    *string
	RecommendedAction              *string
	ErrorCount                     int64
	WarningCount                   int64
	OKCount                        int64
	SuppressedCount                int64
	ConsoleURL                     *string
	LastUpdatedAt                  *string
	CollectorInstanceID            *string
	CanonicalFindingUID            string
	DeduplicatedAgainstSecurityHub bool
	AffectedResourceEdges          []ResourceEdge
}

// TrustedAdvisorStatusRank maps closed Trusted Advisor status values to
// descending severity order (ERROR > WARNING > OK).
func TrustedAdvisorStatusRank(status string) int {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "ERROR":
		return 3
	case "WARNING":
		return 2
	case "OK":
		return 1
	default:
		return 0
	}
}

func trustedAdvisorSourcePriority(source string) int {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "ta_check":
		return 50
	case "well_architected":
		return 40
	case "rds":
		return 35
	case "compute_optimizer":
		return 30
	case "cost_optimization_hub":
		return 25
	case "other":
		return 20
	case "security_hub":
		return 10
	default:
		return 15
	}
}

// MergeTrustedAdvisorChecks coalesces multiple check rows sharing the same UID
// (same canonical dedup_key across e.g. ta_check and security_hub feeds) into
// one deterministic TrustedAdvisorCheckRow without duplicate rows.
func MergeTrustedAdvisorChecks(rows []TrustedAdvisorCheckRow) TrustedAdvisorCheckRow {
	if len(rows) == 0 {
		return TrustedAdvisorCheckRow{}
	}
	ordered := slices.Clone(rows)
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		pa, pb := trustedAdvisorSourcePriority(a.Source), trustedAdvisorSourcePriority(b.Source)
		if pa != pb {
			return pa > pb
		}
		if cmp := compareTimestampInstants(derefStr(a.LastUpdatedAt), derefStr(b.LastUpdatedAt)); cmp != 0 {
			return cmp > 0
		}
		if a.CheckID != b.CheckID {
			return a.CheckID < b.CheckID
		}
		return a.ScopeID < b.ScopeID
	})

	merged := ordered[0]
	sourceSet := make(map[string]struct{}, len(ordered))
	pillarSet := make(map[string]struct{})
	edgeMap := make(map[string]ResourceEdge)

	for _, r := range ordered {
		if src := strings.ToLower(strings.TrimSpace(r.Source)); src != "" {
			sourceSet[src] = struct{}{}
		}
		for _, s := range r.Sources {
			if src := strings.ToLower(strings.TrimSpace(s)); src != "" {
				sourceSet[src] = struct{}{}
			}
		}
		for _, p := range r.Pillars {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				pillarSet[trimmed] = struct{}{}
			}
		}
		if TrustedAdvisorStatusRank(r.Status) > TrustedAdvisorStatusRank(merged.Status) {
			merged.Status = r.Status
		}
		if merged.Name == "" && r.Name != "" {
			merged.Name = r.Name
		}
		if merged.Region == "" && r.Region != "" {
			merged.Region = r.Region
		}
		merged.RecommendationARN = pickNonEmptyPtr(merged.RecommendationARN, r.RecommendationARN)
		merged.AWSService = pickNonEmptyPtr(merged.AWSService, r.AWSService)
		merged.Category = pickNonEmptyPtr(merged.Category, r.Category)
		merged.Description = pickNonEmptyPtr(merged.Description, r.Description)
		merged.RecommendedAction = pickNonEmptyPtr(merged.RecommendedAction, r.RecommendedAction)
		merged.ConsoleURL = pickNonEmptyPtr(merged.ConsoleURL, r.ConsoleURL)
		merged.CollectorInstanceID = pickNonEmptyPtr(merged.CollectorInstanceID, r.CollectorInstanceID)
		if r.ErrorCount > merged.ErrorCount {
			merged.ErrorCount = r.ErrorCount
		}
		if r.WarningCount > merged.WarningCount {
			merged.WarningCount = r.WarningCount
		}
		if r.OKCount > merged.OKCount {
			merged.OKCount = r.OKCount
		}
		if r.SuppressedCount > merged.SuppressedCount {
			merged.SuppressedCount = r.SuppressedCount
		}
		if r.LastUpdatedAt != nil && strings.TrimSpace(*r.LastUpdatedAt) != "" {
			if merged.LastUpdatedAt == nil || compareTimestampInstants(*r.LastUpdatedAt, *merged.LastUpdatedAt) > 0 {
				v := *r.LastUpdatedAt
				merged.LastUpdatedAt = &v
			}
		}
		if merged.CanonicalFindingUID == "" && strings.TrimSpace(r.CanonicalFindingUID) != "" {
			merged.CanonicalFindingUID = strings.TrimSpace(r.CanonicalFindingUID)
		}
		if r.DeduplicatedAgainstSecurityHub {
			merged.DeduplicatedAgainstSecurityHub = true
		}
		for _, edge := range r.AffectedResourceEdges {
			key := edge.ResourceUID + "|" + edge.ResourceARN + "|" + edge.ResourceID
			if _, exists := edgeMap[key]; !exists {
				edgeMap[key] = edge
			}
		}
	}

	merged.Sources = sortedSetKeys(sourceSet)
	merged.Pillars = sortedSetKeys(pillarSet)
	merged.AffectedResourceEdges = make([]ResourceEdge, 0, len(edgeMap))
	for _, edge := range edgeMap {
		merged.AffectedResourceEdges = append(merged.AffectedResourceEdges, edge)
	}
	sort.Slice(merged.AffectedResourceEdges, func(i, j int) bool {
		a, b := merged.AffectedResourceEdges[i], merged.AffectedResourceEdges[j]
		if a.ResourceUID != b.ResourceUID {
			return a.ResourceUID < b.ResourceUID
		}
		if a.ResourceARN != b.ResourceARN {
			return a.ResourceARN < b.ResourceARN
		}
		return a.ResourceID < b.ResourceID
	})
	return merged
}
