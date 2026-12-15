// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// AnchorKey uniquely keys a finding anchor on (finding_uid, updated_at) so
// duplicate findings within a single generation batch are collapsed.
type AnchorKey struct {
	FindingUID string
	UpdatedAt  string
}

// FindingAnchor is one eligible GuardDuty finding anchor for bounded
// CloudTrail LookupEvents enrichment.
type FindingAnchor struct {
	FindingUID    string
	UpdatedAt     string
	SeverityLabel string
	AnchorKind    string
	AnchorValue   string
	WindowStart   time.Time
	WindowEnd     time.Time
	SourceService string
}

// ExtractGuardDutyAnchors selects eligible GuardDuty findings from scan
// envelopes emitted during the same claim's scan:
//   - source_service == "guardduty"
//   - severity_label in {"HIGH", "CRITICAL"}
//   - is_sample != true (nil or false are eligible; true is excluded)
//   - actor_summary carries a non-blank access_key_id or principal_arn
//
// Duplicate (finding_uid, updated_at) keys within envelopes are collapsed.
func ExtractGuardDutyAnchors(envelopes []facts.Envelope, fallbackNow time.Time) []FindingAnchor {
	if fallbackNow.IsZero() {
		fallbackNow = time.Now().UTC()
	}
	seen := make(map[AnchorKey]struct{})
	anchors := make([]FindingAnchor, 0)

	for _, env := range envelopes {
		if env.FactKind != cloud.SecurityFindingFactKind {
			continue
		}
		finding, err := factschema.DecodeCloudSecurityFinding(factschema.Envelope{
			FactKind:      env.FactKind,
			SchemaVersion: env.SchemaVersion,
			Payload:       env.Payload,
		})
		if err != nil {
			continue
		}
		anchor, ok := anchorFromFinding(finding, env.ObservedAt, fallbackNow)
		if !ok {
			continue
		}
		key := AnchorKey{FindingUID: anchor.FindingUID, UpdatedAt: anchor.UpdatedAt}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		anchors = append(anchors, anchor)
	}

	sortAnchors(anchors)
	return anchors
}

func anchorFromFinding(
	finding securityfindingv1.CloudSecurityFinding,
	observedAt time.Time,
	fallbackNow time.Time,
) (FindingAnchor, bool) {
	if !strings.EqualFold(strings.TrimSpace(finding.SourceService), "guardduty") {
		return FindingAnchor{}, false
	}
	sev := strings.ToUpper(strings.TrimSpace(finding.SeverityLabel))
	if sev != securityfindingv1.SeverityLabelHigh && sev != securityfindingv1.SeverityLabelCritical {
		return FindingAnchor{}, false
	}
	if finding.IsSample != nil && *finding.IsSample {
		return FindingAnchor{}, false
	}
	if finding.ActorSummary == nil {
		return FindingAnchor{}, false
	}

	var anchorKind, anchorValue string
	if finding.ActorSummary.AccessKeyID != nil && strings.TrimSpace(*finding.ActorSummary.AccessKeyID) != "" {
		anchorKind = awsv1.CloudTrailAnchorKindAccessKeyID
		anchorValue = strings.TrimSpace(*finding.ActorSummary.AccessKeyID)
	} else if finding.ActorSummary.PrincipalARN != nil && strings.TrimSpace(*finding.ActorSummary.PrincipalARN) != "" {
		anchorKind = awsv1.CloudTrailAnchorKindPrincipalARN
		anchorValue = strings.TrimSpace(*finding.ActorSummary.PrincipalARN)
	} else {
		return FindingAnchor{}, false
	}

	findingUID := firstNonEmpty(finding.FindingID, finding.DedupKey)
	if findingUID == "" {
		return FindingAnchor{}, false
	}

	firstSeen := parseOptionalRFC3339(finding.FirstSeenAt)
	lastSeen := parseOptionalRFC3339(finding.LastSeenAt)
	anchorTime := fallbackNow.UTC()
	if !observedAt.IsZero() {
		anchorTime = observedAt.UTC()
	}
	windowStart, windowEnd := computeBoundedLookupWindow(firstSeen, lastSeen, anchorTime)

	updatedAt := ""
	if !lastSeen.IsZero() {
		updatedAt = lastSeen.UTC().Format(time.RFC3339Nano)
	} else if !firstSeen.IsZero() {
		updatedAt = firstSeen.UTC().Format(time.RFC3339Nano)
	} else {
		updatedAt = anchorTime.Format(time.RFC3339)
	}

	return FindingAnchor{
		FindingUID:    findingUID,
		UpdatedAt:     updatedAt,
		SeverityLabel: sev,
		AnchorKind:    anchorKind,
		AnchorValue:   anchorValue,
		WindowStart:   windowStart,
		WindowEnd:     windowEnd,
		SourceService: "guardduty",
	}, true
}

// computeBoundedLookupWindow returns [firstSeen - 1h, lastSeen + 1h] clamped
// to awsv1.CloudTrailActivityMaxWindow (24h), preserving the most recent 24h
// when the raw span exceeds the hard cap.
func computeBoundedLookupWindow(firstSeen, lastSeen, fallback time.Time) (time.Time, time.Time) {
	if firstSeen.IsZero() && lastSeen.IsZero() {
		firstSeen = fallback.UTC()
		lastSeen = fallback.UTC()
	} else if firstSeen.IsZero() {
		firstSeen = lastSeen.UTC()
	} else if lastSeen.IsZero() {
		lastSeen = firstSeen.UTC()
	}
	if lastSeen.Before(firstSeen) {
		firstSeen, lastSeen = lastSeen, firstSeen
	}
	start := firstSeen.UTC().Add(-lookupWindowPadding)
	end := lastSeen.UTC().Add(lookupWindowPadding)
	if end.Sub(start) > awsv1.CloudTrailActivityMaxWindow {
		start = end.Add(-awsv1.CloudTrailActivityMaxWindow)
	}
	return start, end
}

func parseOptionalRFC3339(raw *string) time.Time {
	if raw == nil {
		return time.Time{}
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}

func sortAnchors(anchors []FindingAnchor) {
	sort.Slice(anchors, func(i, j int) bool {
		pi := severityRank(anchors[i].SeverityLabel)
		pj := severityRank(anchors[j].SeverityLabel)
		if pi != pj {
			return pi < pj
		}
		if anchors[i].FindingUID != anchors[j].FindingUID {
			return anchors[i].FindingUID < anchors[j].FindingUID
		}
		return anchors[i].UpdatedAt < anchors[j].UpdatedAt
	})
}

func severityRank(sev string) int {
	switch strings.ToUpper(strings.TrimSpace(sev)) {
	case securityfindingv1.SeverityLabelCritical:
		return 0
	case securityfindingv1.SeverityLabelHigh:
		return 1
	default:
		return 2
	}
}
