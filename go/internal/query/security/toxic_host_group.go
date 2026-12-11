// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	maxToxicGroupFetchLimit = 2000
	multiRuleRiskBonus      = 5
)

// buildToxicHostHydrationQuery enriches returned toxic-combination host summaries
// with EC2 Name tag and instance_profile_arn via the CloudResource(uid) unique
// constraint (NodeUniqueIndexSeek, zero OPTIONAL MATCH), enforcing scope
// isolation when access is scoped.
func buildToxicHostHydrationQuery(
	access querycontract.RepositoryAccessFilter,
	hostUIDs []string,
) (string, map[string]any) {
	if access.Empty() || len(hostUIDs) == 0 {
		return "", nil
	}
	params := map[string]any{
		"host_uids": hostUIDs,
	}
	scopeFilter := ""
	if access.Scoped() {
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
		scopeFilter = "\nWHERE h.scope_id IN $allowed_scope_ids"
	}
	cypher := "UNWIND $host_uids AS target_host_uid\n" +
		"MATCH (h:CloudResource {uid: target_host_uid})" + scopeFilter + "\n" +
		"RETURN h.uid AS host_uid,\n" +
		"       coalesce(h.name, '') AS host_name,\n" +
		"       coalesce(h.instance_profile_arn, '') AS instance_profile_arn\n" +
		"ORDER BY h.uid ASC"
	return cypher, params
}

func buildToxicCombinationsHostGroupQuery(access querycontract.RepositoryAccessFilter, pq parsedQuery) (string, map[string]any) {
	predicates, params := buildToxicCombinationPredicates(access, pq)
	params["group_fetch_limit"] = maxToxicGroupFetchLimit

	cypher := `MATCH (f:ToxicCombinationFinding)
WHERE ` + strings.Join(predicates, "\n  AND ") + `
RETURN f.uid AS uid,
       f.rule_id AS rule_id,
       f.title AS title,
       f.severity AS severity,
       f.risk_score AS risk_score,
       f.factor_count AS factor_count,
       f.factors_json AS factors_json,
       f.evidence_ids AS evidence_ids,
       f.omitted_collectors AS omitted_collectors,
       f.host_uid AS host_uid,
       f.host_arn AS host_arn,
       f.host_resource_id AS host_resource_id,
       f.host_name AS host_name,
       f.account_id AS account_id,
       f.region AS region,
       f.environment AS environment
ORDER BY f.risk_score DESC, f.factor_count DESC, f.uid ASC
LIMIT $group_fetch_limit`

	return cypher, params
}

func severityOrderRank(sev string) int {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return 4
	case "high":
		return 3
	case "medium":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

type hostFindingAccumulator struct {
	primary           Finding
	ruleIDs           map[string]struct{}
	factorsByID       map[string]ToxicFactor
	factorOrder       []string
	evidenceIDs       []string
	omittedCollectors []string
	maxRiskScore      int
	maxFactorCount    int
}

func mergeToxicFindingsByHost(rows []map[string]any, offset, limit int, hitFetchCap bool) ([]Finding, bool, int) {
	if len(rows) == 0 {
		return []Finding{}, hitFetchCap, 0
	}
	byHost := make(map[string]*hostFindingAccumulator, len(rows))
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		f := decodeFindingRow(row)
		hostKey := strings.TrimSpace(f.Host.UID)
		if hostKey == "" {
			hostKey = strings.TrimSpace(f.Host.ResourceID)
		}
		if hostKey == "" {
			hostKey = f.UID
		}
		acc, exists := byHost[hostKey]
		if !exists {
			acc = &hostFindingAccumulator{
				primary:        f,
				ruleIDs:        make(map[string]struct{}, 4),
				factorsByID:    make(map[string]ToxicFactor, len(f.Factors)),
				maxRiskScore:   f.RiskScore,
				maxFactorCount: f.FactorCount,
			}
			byHost[hostKey] = acc
			keys = append(keys, hostKey)
		} else {
			if f.RiskScore > acc.maxRiskScore ||
				(f.RiskScore == acc.maxRiskScore && severityOrderRank(f.Severity) > severityOrderRank(acc.primary.Severity)) {
				acc.primary.UID = f.UID
				acc.primary.RuleID = f.RuleID
				acc.primary.Title = f.Title
				acc.maxRiskScore = f.RiskScore
			}
			if severityOrderRank(f.Severity) > severityOrderRank(acc.primary.Severity) {
				acc.primary.Severity = f.Severity
			}
			if f.FactorCount > acc.maxFactorCount {
				acc.maxFactorCount = f.FactorCount
			}
			mergeHostSummaryMissing(&acc.primary.Host, f.Host)
		}
		if f.RuleID != "" {
			acc.ruleIDs[f.RuleID] = struct{}{}
		}
		for _, factor := range f.Factors {
			fid := factor.FactorID
			if fid == "" {
				fid = factor.Category + ":" + factor.Summary
			}
			if prev, ok := acc.factorsByID[fid]; ok {
				if factor.Weight > prev.Weight {
					prev.Weight = factor.Weight
				}
				prev.EvidenceIDs = mergeUniqueStrings(prev.EvidenceIDs, factor.EvidenceIDs, maxEvidenceIDsShown)
				acc.factorsByID[fid] = prev
			} else {
				acc.factorsByID[fid] = factor
				acc.factorOrder = append(acc.factorOrder, fid)
			}
		}
		acc.evidenceIDs = append(acc.evidenceIDs, f.EvidenceIDs...)
		acc.omittedCollectors = append(acc.omittedCollectors, f.OmittedCollectors...)
	}

	merged := make([]Finding, 0, len(keys))
	for _, hostKey := range keys {
		acc := byHost[hostKey]
		ruleList := make([]string, 0, len(acc.ruleIDs))
		for rid := range acc.ruleIDs {
			ruleList = append(ruleList, rid)
		}
		sort.Strings(ruleList)

		factors := make([]ToxicFactor, 0, len(acc.factorOrder))
		weightSum := 0
		for _, fid := range acc.factorOrder {
			f := acc.factorsByID[fid]
			weightSum += f.Weight
			if len(factors) < maxFactorsPerFinding {
				factors = append(factors, f)
			}
		}
		sort.Slice(factors, func(i, j int) bool {
			if factors[i].Weight != factors[j].Weight {
				return factors[i].Weight > factors[j].Weight
			}
			return factors[i].FactorID < factors[j].FactorID
		})

		combinedScore := max(acc.maxRiskScore, weightSum)
		if len(ruleList) > 1 {
			combinedScore += multiRuleRiskBonus * (len(ruleList) - 1)
		}
		factorCount := max(acc.maxFactorCount, len(factors))

		title := acc.primary.Title
		if len(ruleList) > 1 {
			title = truncateText(fmt.Sprintf("%s (+%d more toxic rules)", acc.primary.Title, len(ruleList)-1), maxSummaryBytes)
		}

		merged = append(merged, Finding{
			UID:               acc.primary.UID,
			RuleID:            acc.primary.RuleID,
			RuleIDs:           ruleList,
			MatchedRuleCount:  len(ruleList),
			Title:             title,
			Severity:          acc.primary.Severity,
			RiskScore:         combinedScore,
			FactorCount:       factorCount,
			Factors:           factors,
			EvidenceIDs:       mergeUniqueStrings(nil, acc.evidenceIDs, maxEvidenceIDsShown),
			OmittedCollectors: mergeUniqueStrings(nil, acc.omittedCollectors, maxFactorsPerFinding),
			Host:              acc.primary.Host,
		})
	}

	sort.Slice(merged, func(i, j int) bool {
		if merged[i].RiskScore != merged[j].RiskScore {
			return merged[i].RiskScore > merged[j].RiskScore
		}
		if merged[i].FactorCount != merged[j].FactorCount {
			return merged[i].FactorCount > merged[j].FactorCount
		}
		if merged[i].Host.UID != merged[j].Host.UID {
			return merged[i].Host.UID < merged[j].Host.UID
		}
		return merged[i].UID < merged[j].UID
	})

	totalMatched := len(merged)
	if offset >= len(merged) {
		return []Finding{}, hitFetchCap, totalMatched
	}
	window := merged[offset:]
	truncated := hitFetchCap
	if len(window) > limit {
		truncated = true
		window = window[:limit]
	}
	return window, truncated, totalMatched
}

func mergeHostSummaryMissing(dst *HostSummary, src HostSummary) {
	if dst.UID == "" {
		dst.UID = src.UID
	}
	if dst.ARN == "" {
		dst.ARN = src.ARN
	}
	if dst.ResourceID == "" {
		dst.ResourceID = src.ResourceID
	}
	if dst.Name == "" {
		dst.Name = src.Name
	}
	if dst.AccountID == "" {
		dst.AccountID = src.AccountID
	}
	if dst.AccountName == "" {
		dst.AccountName = src.AccountName
	}
	if dst.Region == "" {
		dst.Region = src.Region
	}
	if dst.Environment == "" {
		dst.Environment = src.Environment
	}
	if dst.InstanceProfile == "" {
		dst.InstanceProfile = src.InstanceProfile
	}
}

func (h *Handler) hydrateToxicHostMetadata(ctx context.Context, access querycontract.RepositoryAccessFilter, findings []Finding) {
	if h == nil || h.Neo4j == nil || len(findings) == 0 {
		return
	}
	hostUIDs := make([]string, 0, len(findings))
	accountIDs := make([]string, 0, len(findings))
	for _, f := range findings {
		if f.Host.UID != "" {
			hostUIDs = append(hostUIDs, f.Host.UID)
		}
		if f.Host.AccountID != "" {
			accountIDs = append(accountIDs, f.Host.AccountID)
		}
	}

	if uniqueHosts := dedupSortedNonEmpty(hostUIDs); len(uniqueHosts) > 0 {
		hostCypher, hostParams := buildToxicHostHydrationQuery(access, uniqueHosts)
		if hostCypher != "" {
			rows, err := h.Neo4j.Run(ctx, hostCypher, hostParams)
			if err != nil {
				trace.SpanFromContext(ctx).RecordError(err)
				if h.Logger != nil {
					h.Logger.WarnContext(ctx, "toxic host metadata hydration query failed",
						"route", routeToxicCombinations,
						"host_count", len(uniqueHosts),
						"error", truncateText(err.Error(), 256),
					)
				}
			} else {
				type hostMeta struct {
					name            string
					instanceProfile string
				}
				byUID := make(map[string]hostMeta, len(rows))
				for _, row := range rows {
					uid := stringValue(row["host_uid"])
					if uid == "" {
						continue
					}
					byUID[uid] = hostMeta{
						name:            stringValue(row["host_name"]),
						instanceProfile: stringValue(row["instance_profile_arn"]),
					}
				}
				for i := range findings {
					meta, ok := byUID[findings[i].Host.UID]
					if !ok {
						continue
					}
					if meta.name != "" && (findings[i].Host.Name == "" || findings[i].Host.Name == findings[i].Host.ResourceID) {
						findings[i].Host.Name = meta.name
					}
					if meta.instanceProfile != "" && findings[i].Host.InstanceProfile == "" {
						findings[i].Host.InstanceProfile = meta.instanceProfile
					}
				}
			}
		}
	}

	if accountNames := h.hydrateAccountNames(ctx, access, routeToxicCombinations, accountIDs); len(accountNames) > 0 {
		for i := range findings {
			if findings[i].Host.AccountName == "" && findings[i].Host.AccountID != "" {
				findings[i].Host.AccountName = accountNames[findings[i].Host.AccountID]
			}
		}
	}
}
