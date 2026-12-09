// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	maxCorrelationCodeFindings  = 50
	maxCorrelationAlerts        = 50
	maxCorrelationCloudFindings = 50
	maxCorrelationToxicHosts    = 50
	maxCorrelationAnchorProbes  = 10
)

var cveIDPattern = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,}$`)

func normalizeAndValidateCVEID(raw string) (string, error) {
	normalized := strings.ToUpper(strings.TrimSpace(raw))
	if !cveIDPattern.MatchString(normalized) {
		return "", fmt.Errorf("cve_id must match CVE-YYYY-NNNN (at least 4 digits)")
	}
	return normalized, nil
}

// buildCVECorrelationCloudFindingsQuery seeks active :CloudSecurityFinding nodes
// matching an AWS Inspector v2 PACKAGE_VULNERABILITY/<CVE> finding_type, bare
// <CVE> finding_type, or explicit cve_id property using a CALL { ... UNION ... }
// of two independent index seeks (cloud_security_finding_finding_type and
// cloud_security_finding_cve_id) so Neo4j never falls back to a broad
// record_state = 'ACTIVE' scan.
func buildCVECorrelationCloudFindingsQuery(
	access querycontract.RepositoryAccessFilter,
	cveID string,
) (string, map[string]any) {
	params := map[string]any{
		"cve_id":        cveID,
		"finding_types": []string{"PACKAGE_VULNERABILITY/" + cveID, cveID},
		"limit":         maxCorrelationCloudFindings,
	}
	outerPredicates := []string{
		"f.record_state = 'ACTIVE'",
	}
	if access.Scoped() {
		outerPredicates = append(outerPredicates, "(f.scope_id IN $allowed_scope_ids OR any(sid IN coalesce(f.scope_ids, []) WHERE sid IN $allowed_scope_ids))")
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
	}
	cypher := "CALL {\n" +
		"  MATCH (f:CloudSecurityFinding)\n" +
		"  WHERE f.finding_type IN $finding_types\n" +
		"  RETURN f\n" +
		"  UNION\n" +
		"  MATCH (f:CloudSecurityFinding)\n" +
		"  WHERE f.cve_id = $cve_id\n" +
		"  RETURN f\n" +
		"}\nWITH f\nWHERE " + strings.Join(outerPredicates, " AND ") +
		"\nRETURN\n" + cloudSecurityFindingReturnColumns + "\n" +
		cloudSecurityFindingOrderClause + "\nLIMIT $limit"
	return cypher, params
}

// buildCVECorrelationToxicHostsQuery seeks :ToxicCombinationFinding nodes whose
// host_uid matches any affected cloud resource UID via the indexed
// toxic_combination_finding_host_uid property.
func buildCVECorrelationToxicHostsQuery(
	access querycontract.RepositoryAccessFilter,
	hostUIDs []string,
) (string, map[string]any) {
	params := map[string]any{
		"host_uids": hostUIDs,
		"limit":     maxCorrelationToxicHosts,
	}
	predicates := []string{
		"f.host_uid IN $host_uids",
	}
	if access.Scoped() {
		predicates = append(predicates, "f.scope_id IN $allowed_scope_ids")
		params["allowed_scope_ids"] = ownership.GrantIDs(access)
	}
	cypher := "MATCH (f:ToxicCombinationFinding)\nWHERE " + strings.Join(predicates, " AND ") + `
RETURN f.uid AS uid,
       coalesce(f.rule_id, '') AS rule_id,
       coalesce(f.title, '') AS title,
       coalesce(f.severity, '') AS severity,
       coalesce(f.risk_score, 0) AS risk_score,
       coalesce(f.factor_count, 0) AS factor_count,
       coalesce(f.host_uid, '') AS host_uid,
       coalesce(f.host_arn, '') AS host_arn,
       coalesce(f.account_id, '') AS account_id,
       coalesce(f.region, '') AS region
ORDER BY coalesce(f.risk_score, 0) DESC, f.uid ASC
LIMIT $limit`
	return cypher, params
}

const cveCorrelationContainerImageCypher = `UNWIND $digests AS target_digest
MATCH (img:ContainerImage {digest: target_digest})
RETURN coalesce(img.digest, '') AS digest,
       coalesce(img.image_ref, '') AS image_ref,
       coalesce(img.repository_id, '') AS repository_id
LIMIT $limit`

func decodeToxicHostRow(row map[string]any) CVEBlastRadiusHost {
	return CVEBlastRadiusHost{
		FindingUID:  stringValue(row["uid"]),
		RuleID:      stringValue(row["rule_id"]),
		Title:       truncateText(stringValue(row["title"]), maxSummaryBytes),
		Severity:    stringValue(row["severity"]),
		RiskScore:   intValue(row["risk_score"]),
		FactorCount: intValue(row["factor_count"]),
		HostUID:     stringValue(row["host_uid"]),
		HostARN:     stringValue(row["host_arn"]),
		AccountID:   stringValue(row["account_id"]),
		Region:      stringValue(row["region"]),
	}
}
