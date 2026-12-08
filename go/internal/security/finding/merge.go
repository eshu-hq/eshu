// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"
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

// ResourceEdge represents one verified :CloudSecurityFinding-[:AFFECTS]->:CloudResource link.
type ResourceEdge struct {
	ResourceUID  string `json:"resource_uid,omitempty"`
	ResourceType string `json:"resource_type,omitempty"`
	ResourceARN  string `json:"resource_arn,omitempty"`
	ResourceID   string `json:"resource_id,omitempty"`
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
	ConsoleURL            *string        `json:"console_url,omitempty"`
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
	ScopeID                 string
	ScopeIDs                []string
	GenerationID            string
	AffectedResourceEdges   []ResourceEdge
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
		ConsoleURL:            row.ConsoleURL,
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
// earliest first_seen_at, latest last_seen_at, max severity/event_count, and
// unioned affected resources.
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

		if c.SeverityScore != nil && (merged.SeverityScore == nil || *c.SeverityScore > *merged.SeverityScore) {
			v := *c.SeverityScore
			merged.SeverityScore = &v
		}
		if c.EventCount != nil && (merged.EventCount == nil || *c.EventCount > *merged.EventCount) {
			v := *c.EventCount
			merged.EventCount = &v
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

	contribBytes, err := json.Marshal(combined)
	if err != nil {
		return Row{}, fmt.Errorf("marshal source contributions for %q: %w", uid, err)
	}
	merged.SourceContributionsJSON = string(contribBytes)
	return merged, nil
}

func sortedSetKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func compareTimestampInstants(a, b string) int {
	sa, sb := strings.TrimSpace(a), strings.TrimSpace(b)
	ta, errA := time.Parse(time.RFC3339Nano, sa)
	tb, errB := time.Parse(time.RFC3339Nano, sb)
	if errA == nil && errB == nil {
		switch {
		case ta.Before(tb):
			return -1
		case ta.After(tb):
			return 1
		default:
			return 0
		}
	}
	switch {
	case sa < sb:
		return -1
	case sa > sb:
		return 1
	default:
		return 0
	}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func pickNonEmptyPtr(cur, fallback *string) *string {
	if cur != nil && strings.TrimSpace(*cur) != "" {
		return cur
	}
	if fallback != nil && strings.TrimSpace(*fallback) != "" {
		v := *fallback
		return &v
	}
	return cur
}

func pickActionSummary(cur, fb *ActionSummary) *ActionSummary {
	if fb == nil {
		return cur
	}
	if cur == nil {
		cp := *fb
		return &cp
	}
	out := *cur
	out.ServiceName = pickNonEmptyPtr(out.ServiceName, fb.ServiceName)
	out.Operation = pickNonEmptyPtr(out.Operation, fb.Operation)
	out.Direction = pickNonEmptyPtr(out.Direction, fb.Direction)
	out.Protocol = pickNonEmptyPtr(out.Protocol, fb.Protocol)
	out.Domain = pickNonEmptyPtr(out.Domain, fb.Domain)
	if out.RemotePort == nil && fb.RemotePort != nil {
		v := *fb.RemotePort
		out.RemotePort = &v
	}
	if out.Blocked == nil && fb.Blocked != nil {
		v := *fb.Blocked
		out.Blocked = &v
	}
	return &out
}

func pickActorSummary(cur, fb *ActorSummary) *ActorSummary {
	if fb == nil {
		return cur
	}
	if cur == nil {
		cp := *fb
		return &cp
	}
	out := *cur
	out.PrincipalARN = pickNonEmptyPtr(out.PrincipalARN, fb.PrincipalARN)
	out.PrincipalType = pickNonEmptyPtr(out.PrincipalType, fb.PrincipalType)
	out.AccessKeyID = pickNonEmptyPtr(out.AccessKeyID, fb.AccessKeyID)
	out.RemoteIP = pickNonEmptyPtr(out.RemoteIP, fb.RemoteIP)
	out.RemoteASN = pickNonEmptyPtr(out.RemoteASN, fb.RemoteASN)
	out.RemoteCountry = pickNonEmptyPtr(out.RemoteCountry, fb.RemoteCountry)
	out.UserAgent = pickNonEmptyPtr(out.UserAgent, fb.UserAgent)
	return &out
}

func slicesCloneEdges(in []ResourceEdge) []ResourceEdge {
	if len(in) == 0 {
		return nil
	}
	out := make([]ResourceEdge, len(in))
	copy(out, in)
	return out
}
