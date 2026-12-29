// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/security/redact"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

const redactedMarkerPrefix = "redacted:hmac-sha256:"

type controlPlaneExtraction struct {
	detectorArchived        []secfinding.DetectorArchivedSummary
	accountMetadata         []cloudposture.AccountMetadataRow
	observedControlServices map[string]struct{}
}

func (c controlPlaneExtraction) hasService(service string) bool {
	if len(c.observedControlServices) == 0 {
		return false
	}
	_, ok := c.observedControlServices[service]
	return ok
}

func (c controlPlaneExtraction) findingServices() []string {
	var out []string
	for _, svc := range []string{"guardduty", "inspector2", "securityhub"} {
		if c.hasService(svc) {
			out = append(out, svc)
		}
	}
	return out
}

func (c controlPlaneExtraction) hasAnyControlPlane() bool {
	return len(c.observedControlServices) > 0
}

// isControlPlaneResourceType reports whether an aws_resource type is one of
// the security control-plane types this pass consumes.
func isControlPlaneResourceType(resourceType string) bool {
	switch resourceType {
	case awsv1.ResourceTypeGuardDutyDetector,
		"aws_securityhub_hub",
		"aws_inspector2_account",
		"aws_trusted_advisor_account",
		"aws_organizations_account":
		return true
	default:
		return false
	}
}

func extractControlPlaneMetadata(
	scopeID string,
	generationID string,
	envelopes []facts.Envelope,
	fence generationFence,
) (controlPlaneExtraction, []factdecode.QuarantinedFact, error) {
	scopeAcct, _, _, scopeIsAWS := cloudjoin.ParseAWSScopeID(scopeID)
	out := controlPlaneExtraction{
		observedControlServices: make(map[string]struct{}),
	}
	detectorsByUID := make(map[string]secfinding.DetectorArchivedSummary)
	accountsByID := make(map[string]cloudposture.AccountMetadataRow)
	var quarantined []factdecode.QuarantinedFact

	for _, env := range envelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		res, err := schemadecode.DecodeAWSResource(env)
		if err != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return controlPlaneExtraction{}, nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}
		rt := strings.ToLower(strings.TrimSpace(res.ResourceType))
		// A control-plane resource for another account than the AWS scope's
		// is quarantined like the sibling extract decoders reject it: it
		// covers no service and writes no foreign account metadata. Other
		// aws_resource types are not this pass's input and stay ignored.
		if scopeIsAWS && isControlPlaneResourceType(rt) && strings.TrimSpace(res.AccountID) != scopeAcct {
			quarantined = append(quarantined, factdecode.QuarantinedFact{
				FactID:         env.FactID,
				FactKind:       env.FactKind,
				Field:          "account_id",
				Classification: factschema.ClassificationInputInvalid,
			})
			continue
		}
		switch rt {
		case awsv1.ResourceTypeGuardDutyDetector:
			out.observedControlServices["guardduty"] = struct{}{}
			if summary, ok := extractGuardDutyDetectorArchivedSummary(scopeID, generationID, res, env.ObservedAt, fence); ok {
				if existing, seen := detectorsByUID[summary.DetectorUID]; !seen || secfinding.DetectorArchivedSummarySupersedes(summary, existing) {
					detectorsByUID[summary.DetectorUID] = summary
				}
			}
		case "aws_securityhub_hub":
			out.observedControlServices["securityhub"] = struct{}{}
		case "aws_inspector2_account":
			out.observedControlServices["inspector2"] = struct{}{}
		case "aws_trusted_advisor_account":
			out.observedControlServices["trustedadvisor"] = struct{}{}
		case "aws_organizations_account":
			out.observedControlServices["organizations"] = struct{}{}
			if row, ok := extractOrganizationsAccountMetadata(scopeID, generationID, res, env.ObservedAt, fence); ok {
				accountsByID[row.AccountID] = row
			}
		}
	}

	if len(detectorsByUID) > 0 {
		uids := make([]string, 0, len(detectorsByUID))
		for uid := range detectorsByUID {
			uids = append(uids, uid)
		}
		sort.Strings(uids)
		out.detectorArchived = make([]secfinding.DetectorArchivedSummary, 0, len(uids))
		for _, uid := range uids {
			out.detectorArchived = append(out.detectorArchived, detectorsByUID[uid])
		}
	}
	if len(accountsByID) > 0 {
		ids := make([]string, 0, len(accountsByID))
		for id := range accountsByID {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		out.accountMetadata = make([]cloudposture.AccountMetadataRow, 0, len(ids))
		for _, id := range ids {
			out.accountMetadata = append(out.accountMetadata, accountsByID[id])
		}
	}
	return out, quarantined, nil
}

func extractGuardDutyDetectorArchivedSummary(
	scopeID string,
	generationID string,
	res awsv1.Resource,
	envObserved time.Time,
	fence generationFence,
) (secfinding.DetectorArchivedSummary, bool) {
	attrs := awsResourceNestedAttributes(res.Attributes)
	if len(attrs) == 0 {
		return secfinding.DetectorArchivedSummary{}, false
	}
	totalCount, hasTotal := anyInt64(attrs["archived_finding_count"])
	byType, hasByType := parseArchivedCountsByType(attrs["archived_counts_by_type"])
	if !hasTotal && !hasByType {
		return secfinding.DetectorArchivedSummary{}, false
	}
	if !hasTotal {
		for _, item := range byType {
			totalCount += item.Count
		}
	}
	resID := strings.TrimSpace(res.ResourceID)
	if resID == "" {
		resID = strings.TrimSpace(derefPtr(res.ARN))
	}
	if resID == "" {
		return secfinding.DetectorArchivedSummary{}, false
	}
	uid := cloudjoin.CloudResourceUID(res.AccountID, res.Region, awsv1.ResourceTypeGuardDutyDetector, resID)
	observedAt := resolveEnvelopeObservedTime(envObserved, fence.observedAt)
	return secfinding.DetectorArchivedSummary{
		DetectorUID:          uid,
		AccountID:            strings.TrimSpace(res.AccountID),
		Region:               strings.TrimSpace(res.Region),
		DetectorID:           resID,
		ScopeID:              scopeID,
		GenerationID:         generationID,
		FencingToken:         fence.fencingToken,
		ObservedAt:           observedAt,
		ArchivedFindingCount: totalCount,
		ArchivedCountsByType: byType,
	}, true
}

func parseArchivedCountsByType(raw any) ([]secfinding.DetectorArchivedCount, bool) {
	if raw == nil {
		return nil, false
	}
	merged := make(map[string]int64)
	switch typed := raw.(type) {
	case []any:
		for _, elem := range typed {
			m, ok := elem.(map[string]any)
			if !ok {
				continue
			}
			ft, _ := m["finding_type"].(string)
			ft = strings.TrimSpace(ft)
			cnt, hasCnt := anyInt64(m["count"])
			if ft != "" && hasCnt {
				merged[ft] += cnt
			}
		}
	case []map[string]any:
		for _, m := range typed {
			ft, _ := m["finding_type"].(string)
			ft = strings.TrimSpace(ft)
			cnt, hasCnt := anyInt64(m["count"])
			if ft != "" && hasCnt {
				merged[ft] += cnt
			}
		}
	case map[string]any:
		for k, v := range typed {
			ft := strings.TrimSpace(k)
			cnt, hasCnt := anyInt64(v)
			if ft != "" && hasCnt {
				merged[ft] += cnt
			}
		}
	default:
		return nil, false
	}

	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]secfinding.DetectorArchivedCount, 0, len(keys))
	for _, k := range keys {
		out = append(out, secfinding.DetectorArchivedCount{
			FindingType: k,
			Count:       merged[k],
		})
	}
	return out, true
}

func extractOrganizationsAccountMetadata(
	scopeID string,
	generationID string,
	res awsv1.Resource,
	envObserved time.Time,
	fence generationFence,
) (cloudposture.AccountMetadataRow, bool) {
	attrs := awsResourceNestedAttributes(res.Attributes)
	acctID := firstNonBlankStr(attrStr(attrs, "account_id"), safePlaintextStr(res.ResourceID))
	if acctID == "" {
		return cloudposture.AccountMetadataRow{}, false
	}
	alias := firstNonBlankStr(
		safePlaintextStr(derefPtr(res.Name)),
		firstNonBlankStr(
			attrStr(attrs, "alias"),
			firstNonBlankStr(attrStr(attrs, "name"), attrStr(attrs, "account_name")),
		),
	)
	orgUnitID := firstNonBlankStr(attrStr(attrs, "org_unit_id"), attrStr(attrs, "parent_id"))
	orgUnitPath := firstNonBlankStr(attrStr(attrs, "org_unit_path"), attrStr(attrs, "ou_path"))
	status := firstNonBlankStr(safePlaintextStr(derefPtr(res.State)), attrStr(attrs, "status"))

	var tags map[string]string
	if res.Tags != nil && len(*res.Tags) > 0 {
		cleaned := make(map[string]string, len(*res.Tags))
		for k, v := range *res.Tags {
			if clean := safePlaintextStr(v); clean != "" {
				cleaned[k] = clean
			}
		}
		if len(cleaned) > 0 {
			tags = cleaned
		}
	}
	env := cloudposture.ClassifyAccountEnvironment(alias, orgUnitPath, tags)
	observedAt := resolveEnvelopeObservedTime(envObserved, fence.observedAt)
	return cloudposture.AccountMetadataRow{
		ScopeID:      scopeID,
		Provider:     "aws",
		AccountID:    acctID,
		Alias:        alias,
		Environment:  env,
		OrgUnitID:    orgUnitID,
		OrgUnitPath:  orgUnitPath,
		Status:       status,
		Tags:         tags,
		GenerationID: generationID,
		FencingToken: fence.fencingToken,
		ObservedAt:   observedAt,
	}, true
}

func awsResourceNestedAttributes(raw map[string]any) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	if nested, ok := raw["attributes"].(map[string]any); ok && len(nested) > 0 {
		return nested
	}
	return raw
}

func safePlaintextStr(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, redactedMarkerPrefix) {
		return ""
	}
	return trimmed
}

func attrStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	raw, exists := m[key]
	if !exists || raw == nil || redact.IsRedactedValue(raw) {
		return ""
	}
	v, ok := raw.(string)
	if !ok {
		return ""
	}
	return safePlaintextStr(v)
}

func anyInt64(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case float64:
		return int64(v), true
	case float32:
		return int64(v), true
	default:
		return 0, false
	}
}
