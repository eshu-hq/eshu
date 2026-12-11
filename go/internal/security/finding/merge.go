// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
)

// ActionSummary mirrors sanitized action attributes carried by a finding.
type ActionSummary struct {
	ServiceName *string `json:"service_name,omitempty"`
	Operation   *string `json:"operation,omitempty"`
	Direction   *string `json:"direction,omitempty"`
	Protocol    *string `json:"protocol,omitempty"`
	RemotePort  *int64  `json:"remote_port,omitempty"`
	Domain      *string `json:"domain,omitempty"`
	Blocked     *bool   `json:"blocked,omitempty"`
}

// ActorSummary mirrors sanitized actor attributes carried by a finding.
type ActorSummary struct {
	PrincipalARN  *string `json:"principal_arn,omitempty"`
	PrincipalType *string `json:"principal_type,omitempty"`
	AccessKeyID   *string `json:"access_key_id,omitempty"`
	RemoteIP      *string `json:"remote_ip,omitempty"`
	RemoteASN     *string `json:"remote_asn,omitempty"`
	RemoteCountry *string `json:"remote_country,omitempty"`
	UserAgent     *string `json:"user_agent,omitempty"`
}

// ResourceEdge represents one verified :AFFECTS link to a :CloudResource node,
// optionally carrying per-resource platform and container-image metadata.
type ResourceEdge struct {
	ResourceUID    string   `json:"resource_uid,omitempty"`
	ResourceType   string   `json:"resource_type,omitempty"`
	ResourceARN    string   `json:"resource_arn,omitempty"`
	ResourceID     string   `json:"resource_id,omitempty"`
	Platform       string   `json:"platform,omitempty"`
	ImageDigest    string   `json:"image_digest,omitempty"`
	ImageTags      []string `json:"image_tags,omitempty"`
	RepositoryName string   `json:"repository_name,omitempty"`
}

// Contribution holds one normalized (scope_id, source_service) observation for
// cross-source coalescing and per-source retraction on a single node.
type Contribution struct {
	ScopeID               string         `json:"scope_id"`
	SourceService         string         `json:"source_service"`
	GenerationID          string         `json:"generation_id"`
	Provider              string         `json:"provider"`
	AccountID             string         `json:"account_id"`
	Region                string         `json:"region"`
	FindingID             string         `json:"finding_id"`
	DedupKey              string         `json:"dedup_key"`
	FindingType           string         `json:"finding_type"`
	SeverityLabel         string         `json:"severity_label"`
	RecordState           string         `json:"record_state"`
	CollectorInstanceID   *string        `json:"collector_instance_id,omitempty"`
	ProductName           *string        `json:"product_name,omitempty"`
	FindingARN            *string        `json:"finding_arn,omitempty"`
	DetectorID            *string        `json:"detector_id,omitempty"`
	Category              *string        `json:"category,omitempty"`
	Title                 *string        `json:"title,omitempty"`
	SeverityScore         *float64       `json:"severity_score,omitempty"`
	WorkflowStatus        *string        `json:"workflow_status,omitempty"`
	FirstSeenAt           *string        `json:"first_seen_at,omitempty"`
	LastSeenAt            *string        `json:"last_seen_at,omitempty"`
	EventCount            *int64         `json:"event_count,omitempty"`
	ActionType            *string        `json:"action_type,omitempty"`
	ActionSummary         *ActionSummary `json:"action_summary,omitempty"`
	ActorSummary          *ActorSummary  `json:"actor_summary,omitempty"`
	AffectedResourceEdges []ResourceEdge `json:"affected_resource_edges,omitempty"`
	AffectedImageEdges    []ImageEdge    `json:"affected_image_edges,omitempty"`
	ConsoleURL            *string        `json:"console_url,omitempty"`
	FixAvailable          *bool          `json:"fix_available,omitempty"`
	ExploitAvailable      *bool          `json:"exploit_available,omitempty"`
	EPSSScore             *float64       `json:"epss_score,omitempty"`
	CVEID                 *string        `json:"cve_id,omitempty"`
	PackageName           *string        `json:"package_name,omitempty"`
	InstalledVersion      *string        `json:"installed_version,omitempty"`
	FixedVersion          *string        `json:"fixed_version,omitempty"`
	RemediationAction     *string        `json:"remediation_action,omitempty"`
	ArchivedCount         *int64         `json:"archived_count,omitempty"`
	Platform              *string        `json:"platform,omitempty"`
	ImageDigest           *string        `json:"image_digest,omitempty"`
}

// Row is the materialized :CloudSecurityFinding node payload and resolved edges.
type Row struct {
	UID                     string
	Provider                string
	SourceService           string
	SourceServices          []string
	AccountID               string
	Region                  string
	FindingID               string
	DedupKey                string
	FindingType             string
	SeverityLabel           string
	SeverityRank            int
	RecordState             string
	CollectorInstanceID     *string
	ProductName             *string
	FindingARN              *string
	DetectorID              *string
	Category                *string
	Title                   *string
	SeverityScore           *float64
	WorkflowStatus          *string
	FirstSeenAt             *string
	LastSeenAt              *string
	EventCount              *int64
	ActionType              *string
	ActionSummary           *ActionSummary
	ActorSummary            *ActorSummary
	ConsoleURL              *string
	FixAvailable            *bool
	ExploitAvailable        *bool
	EPSSScore               *float64
	CVEID                   *string
	PackageName             *string
	InstalledVersion        *string
	FixedVersion            *string
	RemediationAction       *string
	ArchivedCount           *int64
	Platform                *string
	ImageDigest             *string
	ScopeID                 string
	ScopeIDs                []string
	GenerationID            string
	AffectedResourceEdges   []ResourceEdge
	AffectedImageEdges      []ImageEdge
	Contributions           map[string]Contribution
	SourceContributionsJSON string
}

// ContributionKey builds the stable map key isolating each (scope_id, source_service).
func ContributionKey(scopeID, sourceService string) string {
	return strings.TrimSpace(scopeID) + "|" + strings.ToLower(strings.TrimSpace(sourceService))
}

// SeverityRank maps closed severity_label values to descending sort priority.
func SeverityRank(label string) int {
	switch strings.ToUpper(strings.TrimSpace(label)) {
	case "CRITICAL":
		return 5
	case "HIGH":
		return 4
	case "MEDIUM":
		return 3
	case "LOW":
		return 2
	case "INFORMATIONAL":
		return 1
	default:
		return 0
	}
}

// sourceServicePriority ranks direct specialized threat/vuln feeds ahead of
// aggregator wrappers when multiple sources describe the same finding.
func sourceServicePriority(service string) int {
	switch strings.ToLower(strings.TrimSpace(service)) {
	case "guardduty":
		return 50
	case "inspector2", "inspector":
		return 40
	case "config":
		return 30
	case "health":
		return 25
	case "securityhub":
		return 10
	default:
		return 20
	}
}

// RowToContribution builds the canonical Contribution entry represented by row.
func RowToContribution(row Row) Contribution {
	return Contribution{
		ScopeID:               row.ScopeID,
		SourceService:         strings.ToLower(strings.TrimSpace(row.SourceService)),
		GenerationID:          row.GenerationID,
		Provider:              row.Provider,
		AccountID:             row.AccountID,
		Region:                row.Region,
		FindingID:             row.FindingID,
		DedupKey:              row.DedupKey,
		FindingType:           row.FindingType,
		SeverityLabel:         row.SeverityLabel,
		RecordState:           row.RecordState,
		CollectorInstanceID:   row.CollectorInstanceID,
		ProductName:           row.ProductName,
		FindingARN:            row.FindingARN,
		DetectorID:            row.DetectorID,
		Category:              row.Category,
		Title:                 row.Title,
		SeverityScore:         row.SeverityScore,
		WorkflowStatus:        row.WorkflowStatus,
		FirstSeenAt:           row.FirstSeenAt,
		LastSeenAt:            row.LastSeenAt,
		EventCount:            row.EventCount,
		ActionType:            row.ActionType,
		ActionSummary:         row.ActionSummary,
		ActorSummary:          row.ActorSummary,
		AffectedResourceEdges: slicesCloneEdges(row.AffectedResourceEdges),
		AffectedImageEdges:    slicesCloneImageEdges(row.AffectedImageEdges),
		ConsoleURL:            row.ConsoleURL,
		FixAvailable:          row.FixAvailable,
		ExploitAvailable:      row.ExploitAvailable,
		EPSSScore:             row.EPSSScore,
		CVEID:                 row.CVEID,
		PackageName:           row.PackageName,
		InstalledVersion:      row.InstalledVersion,
		FixedVersion:          row.FixedVersion,
		RemediationAction:     row.RemediationAction,
		ArchivedCount:         row.ArchivedCount,
		Platform:              row.Platform,
		ImageDigest:           row.ImageDigest,
	}
}

func sortedContributionKeys(combined map[string]Contribution) []string {
	keys := make([]string, 0, len(combined))
	for k := range combined {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := combined[keys[i]], combined[keys[j]]
		aActive := strings.EqualFold(a.RecordState, "ACTIVE")
		bActive := strings.EqualFold(b.RecordState, "ACTIVE")
		if aActive != bActive {
			return aActive
		}
		pa, pb := sourceServicePriority(a.SourceService), sourceServicePriority(b.SourceService)
		if pa != pb {
			return pa > pb
		}
		if cmp := compareTimestampInstants(derefStr(a.LastSeenAt), derefStr(b.LastSeenAt)); cmp != 0 {
			return cmp > 0
		}
		return keys[i] < keys[j]
	})
	return keys
}

// PreferredContributorForResource returns the highest-priority contributor
// asserting resourceUID, matching MergeContributions precedence.
func PreferredContributorForResource(contribs map[string]Contribution, resourceUID string) (Contribution, bool) {
	target := strings.TrimSpace(resourceUID)
	if target == "" || len(contribs) == 0 {
		return Contribution{}, false
	}
	for _, k := range sortedContributionKeys(contribs) {
		c := contribs[k]
		for _, edge := range c.AffectedResourceEdges {
			if strings.TrimSpace(edge.ResourceUID) == target {
				return c, true
			}
		}
	}
	return Contribution{}, false
}

// MergeContributions merges surviving source contributions for uid in
// deterministic priority order while preserving higher-fidelity fields,
// earliest first_seen_at, latest last_seen_at, max severity/event_count/epss/archived_count,
// and unioned affected resources and container images.
func MergeContributions(uid string, existing, incoming map[string]Contribution) (Row, error) {
	combined := make(map[string]Contribution, len(existing)+len(incoming))
	maps.Copy(combined, existing)
	maps.Copy(combined, incoming)
	if len(combined) == 0 {
		return Row{}, fmt.Errorf("merge contributions for %q: empty contribution set", uid)
	}

	keys := sortedContributionKeys(combined)

	primary := combined[keys[0]]
	merged := Row{
		UID:           uid,
		Provider:      primary.Provider,
		SourceService: primary.SourceService,
		AccountID:     primary.AccountID,
		Region:        primary.Region,
		FindingID:     primary.FindingID,
		DedupKey:      primary.DedupKey,
		FindingType:   primary.FindingType,
		SeverityLabel: primary.SeverityLabel,
		RecordState:   primary.RecordState,
		ScopeID:       primary.ScopeID,
		GenerationID:  primary.GenerationID,
		Contributions: combined,
	}

	sourceSet := make(map[string]struct{}, len(keys))
	scopeSet := make(map[string]struct{}, len(keys))
	edgeMap := make(map[string]ResourceEdge)
	imageEdgeMap := make(map[string]ImageEdge)

	for _, k := range keys {
		c := combined[k]
		if c.SourceService != "" {
			sourceSet[c.SourceService] = struct{}{}
		}
		if c.ScopeID != "" {
			scopeSet[c.ScopeID] = struct{}{}
		}
		if SeverityRank(c.SeverityLabel) > SeverityRank(merged.SeverityLabel) {
			merged.SeverityLabel = c.SeverityLabel
		}
		if merged.Provider == "" && c.Provider != "" {
			merged.Provider = c.Provider
		}
		if merged.FindingType == "" && c.FindingType != "" {
			merged.FindingType = c.FindingType
		}
		merged.CollectorInstanceID = pickNonEmptyPtr(merged.CollectorInstanceID, c.CollectorInstanceID)
		merged.ProductName = pickNonEmptyPtr(merged.ProductName, c.ProductName)
		merged.FindingARN = pickNonEmptyPtr(merged.FindingARN, c.FindingARN)
		merged.DetectorID = pickNonEmptyPtr(merged.DetectorID, c.DetectorID)
		merged.Category = pickNonEmptyPtr(merged.Category, c.Category)
		merged.Title = pickNonEmptyPtr(merged.Title, c.Title)
		merged.WorkflowStatus = pickNonEmptyPtr(merged.WorkflowStatus, c.WorkflowStatus)
		merged.ActionType = pickNonEmptyPtr(merged.ActionType, c.ActionType)
		merged.ConsoleURL = pickNonEmptyPtr(merged.ConsoleURL, c.ConsoleURL)
		merged.ActionSummary = pickActionSummary(merged.ActionSummary, c.ActionSummary)
		merged.ActorSummary = pickActorSummary(merged.ActorSummary, c.ActorSummary)
		merged.FixAvailable = pickBoolPtr(merged.FixAvailable, c.FixAvailable)
		merged.ExploitAvailable = pickBoolPtr(merged.ExploitAvailable, c.ExploitAvailable)
		merged.CVEID = pickNonEmptyPtr(merged.CVEID, c.CVEID)
		merged.PackageName = pickNonEmptyPtr(merged.PackageName, c.PackageName)
		merged.InstalledVersion = pickNonEmptyPtr(merged.InstalledVersion, c.InstalledVersion)
		merged.FixedVersion = pickNonEmptyPtr(merged.FixedVersion, c.FixedVersion)
		merged.RemediationAction = pickNonEmptyPtr(merged.RemediationAction, c.RemediationAction)
		merged.Platform = pickNonEmptyPtr(merged.Platform, c.Platform)
		merged.ImageDigest = pickNonEmptyPtr(merged.ImageDigest, c.ImageDigest)

		if c.SeverityScore != nil && (merged.SeverityScore == nil || *c.SeverityScore > *merged.SeverityScore) {
			v := *c.SeverityScore
			merged.SeverityScore = &v
		}
		if c.EPSSScore != nil && (merged.EPSSScore == nil || *c.EPSSScore > *merged.EPSSScore) {
			v := *c.EPSSScore
			merged.EPSSScore = &v
		}
		if c.EventCount != nil && (merged.EventCount == nil || *c.EventCount > *merged.EventCount) {
			v := *c.EventCount
			merged.EventCount = &v
		}
		if c.ArchivedCount != nil && (merged.ArchivedCount == nil || *c.ArchivedCount > *merged.ArchivedCount) {
			v := *c.ArchivedCount
			merged.ArchivedCount = &v
		}
		if c.FirstSeenAt != nil && strings.TrimSpace(*c.FirstSeenAt) != "" {
			if merged.FirstSeenAt == nil || compareTimestampInstants(*c.FirstSeenAt, *merged.FirstSeenAt) < 0 {
				v := *c.FirstSeenAt
				merged.FirstSeenAt = &v
			}
		}
		if c.LastSeenAt != nil && strings.TrimSpace(*c.LastSeenAt) != "" {
			if merged.LastSeenAt == nil || compareTimestampInstants(*c.LastSeenAt, *merged.LastSeenAt) > 0 {
				v := *c.LastSeenAt
				merged.LastSeenAt = &v
			}
		}
		for _, edge := range c.AffectedResourceEdges {
			edgeKey := edge.ResourceUID + "|" + edge.ResourceARN + "|" + edge.ResourceID
			if _, exists := edgeMap[edgeKey]; !exists {
				edgeMap[edgeKey] = edge
			}
		}
		for _, img := range c.AffectedImageEdges {
			imgKey := strings.ToLower(strings.TrimSpace(img.ImageDigest)) + "|" + strings.TrimSpace(img.ImageUID)
			if _, exists := imageEdgeMap[imgKey]; !exists {
				imageEdgeMap[imgKey] = img
			}
		}
	}

	merged.SeverityRank = SeverityRank(merged.SeverityLabel)
	merged.SourceServices = sortedSetKeys(sourceSet)
	merged.ScopeIDs = sortedSetKeys(scopeSet)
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
	if len(imageEdgeMap) > 0 {
		merged.AffectedImageEdges = make([]ImageEdge, 0, len(imageEdgeMap))
		for _, img := range imageEdgeMap {
			merged.AffectedImageEdges = append(merged.AffectedImageEdges, img)
		}
		sort.Slice(merged.AffectedImageEdges, func(i, j int) bool {
			a, b := merged.AffectedImageEdges[i], merged.AffectedImageEdges[j]
			if a.ImageDigest != b.ImageDigest {
				return a.ImageDigest < b.ImageDigest
			}
			return a.ImageUID < b.ImageUID
		})
	}

	contribBytes, err := json.Marshal(combined)
	if err != nil {
		return Row{}, fmt.Errorf("marshal source contributions for %q: %w", uid, err)
	}
	merged.SourceContributionsJSON = string(contribBytes)
	return merged, nil
}
