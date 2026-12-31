// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"sort"
	"strings"

	alertmatch "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity/alert"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// SecurityAlertReconciliationFactKinds is the fact-kind surface the keyed
// security-alert reader loads. It must name exactly the kinds in
// ListActiveSecurityAlertReconciliationFactsQuery's IN list:
// TestSecurityAlertReconciliationKindFilterMatchesQuery pins both
// directions, because a kind the query reads but the writer skips (or vice
// versa) is a wrong answer in one direction.
var SecurityAlertReconciliationFactKinds = factkeys.SecurityAlertReconciliationFactKinds

func securityAlertReconciliationDomainFamiliesForKinds(kinds []string) ([]string, error) {
	seen := make(map[string]bool, len(kinds))
	families := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			return nil, fmt.Errorf("security alert reconciliation domain family for %q: %w", kind, err)
		}
		if !seen[family] {
			seen[family] = true
			families = append(families, family)
		}
	}
	sort.Strings(families)
	return families, nil
}

// securityAlertReconciliationDomainFamilies returns the distinct sorted
// domain families of the two read kinds, derived from
// facts.DomainFamilyForFactKind (#13034). The keyed query renders them as
// the fact.domain_family predicate so a remapping of either kind changes
// the rendered predicate instead of silently pruning the wrong leaf.
func securityAlertReconciliationDomainFamilies() ([]string, error) {
	return securityAlertReconciliationDomainFamiliesForKinds(SecurityAlertReconciliationFactKinds)
}

func securityAlertReconciliationDomainFamilyList() string {
	families, err := securityAlertReconciliationDomainFamilies()
	if err != nil {
		panic(err.Error())
	}
	quoted := make([]string, len(families))
	for i, family := range families {
		quoted[i] = "'" + family + "'"
	}
	return strings.Join(quoted, ", ")
}

// ListActiveSecurityAlertReconciliationFactsKeyedQuery is the keyed form of
// ListActiveSecurityAlertReconciliationFactsQuery (issue #10875, #12901,
// #13034). It drives from security_alert_reconciliation_keys via four
// UNION ALL arms over security_alert_reconciliation_keys_lookup_idx
// (key_kind, key_value, scope_id, generation_id, fact_id), deduplicates
// active (fact_id, scope_id, generation_id) candidates in
// active_candidates AS MATERIALIZED with cursor pushdown, and probes
// fact_records by (domain_family, fact_id) primary key with the derived
// domain_family predicate (outer ORDER BY fact.fact_id ASC). Driving from
// the sidecar instead of OR-ed correlated EXISTS subqueries lets
// PostgreSQL execute Index Only Scans on
// security_alert_reconciliation_keys_lookup_idx rather than scanning every
// active scope in fact_records_scope_generation_idx with correlated
// SubPlans. UNION ALL keeps the dedup hash off the churned candidate rows;
// the SELECT DISTINCT in active_candidates still guarantees multi-key facts
// never duplicate rows or corrupt ORDER BY fact_id ASC / LIMIT cursor
// paging, and no LIMIT is pushed into active_candidates before the outer
// kind/tombstone filters can drop rows from a short page.
var ListActiveSecurityAlertReconciliationFactsKeyedQuery = fmt.Sprintf(`
WITH candidate_keys AS (
    SELECT keys.fact_id, keys.scope_id, keys.generation_id
    FROM security_alert_reconciliation_keys AS keys
    WHERE keys.key_kind = 'repository' AND keys.key_value = ANY($1::text[])
    UNION ALL
    SELECT keys.fact_id, keys.scope_id, keys.generation_id
    FROM security_alert_reconciliation_keys AS keys
    WHERE keys.key_kind = 'package' AND keys.key_value = ANY($2::text[])
    UNION ALL
    SELECT keys.fact_id, keys.scope_id, keys.generation_id
    FROM security_alert_reconciliation_keys AS keys
    WHERE keys.key_kind = 'cve' AND keys.key_value = ANY($3::text[])
    UNION ALL
    SELECT keys.fact_id, keys.scope_id, keys.generation_id
    FROM security_alert_reconciliation_keys AS keys
    WHERE keys.key_kind = 'advisory' AND keys.key_value = ANY($4::text[])
),
active_candidates AS MATERIALIZED (
    SELECT DISTINCT ck.fact_id, ck.scope_id, ck.generation_id
    FROM candidate_keys AS ck
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = ck.scope_id
     AND scope.active_generation_id = ck.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = ck.scope_id
     AND generation.generation_id = ck.generation_id
    WHERE generation.status = 'active'
      AND ($5 = '' OR ck.fact_id > $5)
)
SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN active_candidates AS candidate
  ON candidate.fact_id = fact.fact_id
 AND candidate.scope_id = fact.scope_id
 AND candidate.generation_id = fact.generation_id
WHERE fact.fact_kind IN (
    'security_alert.repository_alert',
    'reducer_package_consumption_correlation'
)
  AND fact.domain_family IN (%s)
  AND fact.is_tombstone = FALSE
ORDER BY fact.fact_id ASC
LIMIT $6
`, securityAlertReconciliationDomainFamilyList())

// securityAlertReconciliationKeyedLimit returns the single-pass keyed cap:
// remaining call budget plus one truncation-probe row, clamped at >= 1.
func securityAlertReconciliationKeyedLimit(tracker *fanout.SupplyChainImpactSupportsCallTracker) int {
	remaining := max(tracker.Max-tracker.Delivered, 0)
	return remaining + 1
}

// listActiveSecurityAlertReconciliationFactsPageKeyed runs the keyed
// security-alert reconciliation fact statement unconditionally (capped at
// keyedLimit) after retirement of the one-shot backfill loop (#12922, #13034).
func listActiveSecurityAlertReconciliationFactsPageKeyed(
	ctx context.Context, env Env, filter alertmatch.SecurityAlertReconciliationFactFilter, cursorFactID string, keyedLimit int,
) ([]facts.Envelope, error) {
	rows, err := env.DB.QueryContext(ctx, ListActiveSecurityAlertReconciliationFactsKeyedQuery, filter.RepositoryIDs, filter.PackageIDs, filter.CVEIDs, filter.GHSAIDs, cursorFactID, keyedLimit)
	if err != nil {
		return nil, fmt.Errorf("list active security alert reconciliation facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var loaded []facts.Envelope
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active security alert reconciliation facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active security alert reconciliation facts: %w", err)
	}
	return loaded, nil
}
