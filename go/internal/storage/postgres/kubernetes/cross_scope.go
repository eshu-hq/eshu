// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/factenvelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// activeAWSResourcesByTargetKeySQL loads active, non-tombstoned aws_resource
// facts whose arn, resource_id, or correlation_anchors element equals any of
// $1, restricted to the resource types in $2. The materialized inner arm
// probes fact_records_aws_resource_target_keys_v1_idx through the literal
// fact_kind = 'aws_resource' predicate (so a generic prepared plan still
// matches the partial index) before the active scope and generation join.
const activeAWSResourcesByTargetKeySQL = `
WITH matched_facts AS MATERIALIZED (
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
        COALESCE(fact.source_uri, '') AS source_uri,
        COALESCE(fact.source_record_id, '') AS source_record_id,
        fact.observed_at,
        fact.is_tombstone,
        fact.payload
    FROM fact_records AS fact
    WHERE fact.domain_family = 'cloud_infra'
      AND fact.fact_kind = 'aws_resource'
      AND fact.is_tombstone = FALSE
      AND eshu_aws_resource_target_keys_v1(fact.payload) && $1::text[]
    OFFSET 0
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
    fact.source_uri,
    fact.source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM matched_facts AS fact
INNER JOIN ingestion_scopes AS s
    ON s.scope_id = fact.scope_id
   AND s.status = 'active'
   AND s.active_generation_id = fact.generation_id
INNER JOIN scope_generations AS g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
WHERE COALESCE(fact.payload->>'resource_type', '') = ANY($2::text[])
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// activeAWSLoadBalancersByHostSQL loads active, non-tombstoned ELBv2 and
// classic ELB aws_resource facts one of whose correlation anchors, folded the
// way NormalizeLoadBalancerHost folds a hostname (trimmed, lowercased,
// trailing dot and dualstack. prefix dropped), is in $1. The ELB scanners
// store the case-preserving AWS DNSName as an anchor, and the target-key GIN
// index is case-sensitive, so this read cannot use it: it walks the active
// generations' aws_resource rows through fact_records_scope_generation_idx,
// the same scope-first shape as the Cloudflare origin and cloud DNS account
// loaders. The result is bounded by the matching balancers, not by the fleet.
const activeAWSLoadBalancersByHostSQL = `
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
    COALESCE(fact.source_uri, '') AS source_uri,
    COALESCE(fact.source_record_id, '') AS source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM ingestion_scopes AS s
INNER JOIN scope_generations AS g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records AS fact
    ON fact.domain_family = 'cloud_infra'
   AND fact.scope_id = s.scope_id
   AND fact.generation_id = s.active_generation_id
   AND fact.fact_kind = 'aws_resource'
   AND fact.is_tombstone = FALSE
WHERE s.status = 'active'
  AND COALESCE(fact.payload->>'resource_type', '') IN ('aws_elbv2_load_balancer', 'aws_elb_load_balancer')
  AND jsonb_typeof(fact.payload->'correlation_anchors') = 'array'
  AND EXISTS (
      SELECT 1
      FROM jsonb_array_elements_text(fact.payload->'correlation_anchors') AS anchor(value)
      WHERE regexp_replace(
                regexp_replace(lower(regexp_replace(anchor.value, '^\s+|\s+$', '', 'g')), '\.$', ''),
                '^dualstack\.', '') = ANY($1::text[])
  )
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// activeDNSRecordsByNameOrAliasSQL loads active-generation DNS records of the
// record types in $3 whose normalized name is in $1 (dns_records_current
// keyset index) or whose normalized alias target is in $2 (the expression
// index on lower(trim(trailing '.' from alias_target_dns_name))). OFFSET 0
// keeps the active-generation check a per-candidate semi-join probe.
const activeDNSRecordsByNameOrAliasSQL = `
SELECT
    r.record_uid,
    r.scope_id,
    r.account_id,
    r.normalized_record_name,
    r.record_type,
    lower(trim(trailing '.' from r.alias_target_dns_name)) AS alias_target,
    r.targets
FROM dns_records_current AS r
WHERE (
        r.normalized_record_name = ANY($1::text[])
     OR (r.alias_target_dns_name <> ''
         AND lower(trim(trailing '.' from r.alias_target_dns_name)) = ANY($2::text[]))
  )
  AND r.record_type = ANY($3::text[])
  AND EXISTS (
      SELECT 1
      FROM ingestion_scopes AS s
      INNER JOIN scope_generations AS g
          ON g.scope_id = s.scope_id
         AND g.generation_id = s.active_generation_id
         AND g.status = 'active'
      WHERE s.scope_id = r.scope_id
        AND s.status = 'active'
        AND s.active_generation_id = r.generation_id
      OFFSET 0
  )
ORDER BY r.record_uid ASC, r.scope_id ASC
`

// activeGitOpsApplicationsByNameSQL loads active, non-tombstoned
// kubernetes_live.gitops_application facts whose payload name is in $1. It
// walks active Kubernetes runtime scope generations through the
// kubernetes_runtime leaf index
// fact_records_kubernetes_runti_scope_id_generation_id_fact_k_idx
// (scope_id, generation_id, fact_kind, observed_at DESC — all three join
// predicates are Index Conds, verified unforced on PG 18.7 by
// TestLookupGitOpsApplicationsLivePopulatedUnforcedPlan) with
// domain_family = 'kubernetes_runtime' partition pruning, adding zero new
// indexes on fact_records.
const activeGitOpsApplicationsByNameSQL = `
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
    COALESCE(fact.source_uri, '') AS source_uri,
    COALESCE(fact.source_record_id, '') AS source_record_id,
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM ingestion_scopes AS s
INNER JOIN scope_generations AS g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records AS fact
    ON fact.domain_family = 'kubernetes_runtime'
   AND fact.scope_id = s.scope_id
   AND fact.generation_id = s.active_generation_id
   AND fact.fact_kind = 'kubernetes_live.gitops_application'
   AND fact.is_tombstone = FALSE
WHERE s.status = 'active'
  AND COALESCE(fact.payload->>'name', '') = ANY($1::text[])
ORDER BY fact.scope_id ASC, fact.observed_at ASC, fact.fact_id ASC
`

// DNSRecordCandidate is one active-generation DNS record a live object
// hostname or load balancer hostname may bridge to.
type DNSRecordCandidate struct {
	// RecordUID is the DNSRecord graph node uid.
	RecordUID string
	// ScopeID is the DNS collector scope that owns the record.
	ScopeID string
	// AccountID is the provider account that owns the hosted zone.
	AccountID string
	// NormalizedName is the lowercased record name without a trailing dot.
	NormalizedName string
	// RecordType is the DNS record type (A, AAAA, CNAME, ...).
	RecordType string
	// AliasTarget is the normalized alias target DNS name, empty for a
	// non-alias record.
	AliasTarget string
	// Targets are the record's literal target values.
	Targets []string
}

// CrossScopeStore reads the cross-scope evidence the live Kubernetes topology
// bridges join against: AWS resources, DNS records, and GitOps applications on
// active generations.
type CrossScopeStore struct {
	DB db.Queryer
}

// NewCrossScopeStore returns a CrossScopeStore over database.
func NewCrossScopeStore(database db.Queryer) *CrossScopeStore {
	return &CrossScopeStore{DB: database}
}

// LookupAWSResources returns every active aws_resource fact of one of
// resourceTypes whose arn, resource_id, or correlation anchor exactly equals
// one of keys. It returns nothing without a query when either set is empty.
func (s *CrossScopeStore) LookupAWSResources(ctx context.Context, keys, resourceTypes []string) ([]facts.Envelope, error) {
	keys, resourceTypes = cleanKeys(keys), cleanKeys(resourceTypes)
	if len(keys) == 0 || len(resourceTypes) == 0 {
		return nil, nil
	}
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("kubernetes cross-scope store database is required")
	}
	rows, err := s.DB.QueryContext(ctx, activeAWSResourcesByTargetKeySQL,
		array.StringArray(keys), array.StringArray(resourceTypes))
	if err != nil {
		return nil, fmt.Errorf("load kubernetes bridge aws_resource targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []facts.Envelope
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan kubernetes bridge aws_resource target: %w", scanErr)
		}
		out = append(out, env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kubernetes bridge aws_resource targets: %w", err)
	}
	return out, nil
}

// LookupAWSLoadBalancers returns every active ELBv2 or classic ELB
// aws_resource fact one of whose correlation anchors normalizes, through
// NormalizeLoadBalancerHost, to one of hosts. Hosts are normalized here, so a
// mixed-case AWS DNSName matches a lowercase, dualstack., or trailing-dot
// Kubernetes hostname. The SQL pre-filter folds the same way; the Go check
// below is the authority for each returned row. It returns nothing without a
// query when hosts is empty.
func (s *CrossScopeStore) LookupAWSLoadBalancers(ctx context.Context, hosts []string) ([]facts.Envelope, error) {
	normalized := make([]string, 0, len(hosts))
	for _, host := range hosts {
		normalized = append(normalized, NormalizeLoadBalancerHost(host))
	}
	normalized = cleanKeys(normalized)
	if len(normalized) == 0 {
		return nil, nil
	}
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("kubernetes cross-scope store database is required")
	}
	rows, err := s.DB.QueryContext(ctx, activeAWSLoadBalancersByHostSQL, array.StringArray(normalized))
	if err != nil {
		return nil, fmt.Errorf("load kubernetes bridge aws load balancers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	wanted := make(map[string]struct{}, len(normalized))
	for _, host := range normalized {
		wanted[host] = struct{}{}
	}
	var out []facts.Envelope
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan kubernetes bridge aws load balancer: %w", scanErr)
		}
		if anchorsMatchHost(env, wanted) {
			out = append(out, env)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kubernetes bridge aws load balancers: %w", err)
	}
	return out, nil
}

// anchorsMatchHost reports whether any correlation anchor of an aws_resource
// envelope normalizes to one of wanted. Decoding runs through the typed
// factschema seam so the store never indexes raw fact payloads.
func anchorsMatchHost(env facts.Envelope, wanted map[string]struct{}) bool {
	resource, err := factschema.DecodeAWSResource(factenvelope.FactSchemaFromInternal(env))
	if err != nil {
		return false
	}
	for _, anchor := range resource.CorrelationAnchors {
		if _, hit := wanted[NormalizeLoadBalancerHost(anchor)]; hit {
			return true
		}
	}
	return false
}

// LookupDNSRecords returns every active-generation DNS record of one of
// recordTypes whose normalized name is in names or whose normalized alias
// target is in aliasTargets. Callers pass names already normalized.
func (s *CrossScopeStore) LookupDNSRecords(ctx context.Context, names, aliasTargets, recordTypes []string) ([]DNSRecordCandidate, error) {
	names, aliasTargets, recordTypes = cleanKeys(names), cleanKeys(aliasTargets), cleanKeys(recordTypes)
	if (len(names) == 0 && len(aliasTargets) == 0) || len(recordTypes) == 0 {
		return nil, nil
	}
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("kubernetes cross-scope store database is required")
	}
	rows, err := s.DB.QueryContext(ctx, activeDNSRecordsByNameOrAliasSQL,
		array.StringArray(names), array.StringArray(aliasTargets), array.StringArray(recordTypes))
	if err != nil {
		return nil, fmt.Errorf("load kubernetes bridge dns record targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []DNSRecordCandidate
	for rows.Next() {
		var record DNSRecordCandidate
		var targets array.StringArray
		if err := rows.Scan(&record.RecordUID, &record.ScopeID, &record.AccountID,
			&record.NormalizedName, &record.RecordType, &record.AliasTarget, &targets); err != nil {
			return nil, fmt.Errorf("scan kubernetes bridge dns record target: %w", err)
		}
		record.Targets = []string(targets)
		out = append(out, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kubernetes bridge dns record targets: %w", err)
	}
	return out, nil
}

// LookupGitOpsApplications returns every active, non-tombstoned
// kubernetes_live.gitops_application fact whose payload name equals one of
// names. It returns nothing without a query when names is empty.
func (s *CrossScopeStore) LookupGitOpsApplications(ctx context.Context, names []string) ([]facts.Envelope, error) {
	names = cleanKeys(names)
	if len(names) == 0 {
		return nil, nil
	}
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("kubernetes cross-scope store database is required")
	}
	rows, err := s.DB.QueryContext(ctx, activeGitOpsApplicationsByNameSQL, array.StringArray(names))
	if err != nil {
		return nil, fmt.Errorf("load kubernetes bridge gitops applications: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []facts.Envelope
	for rows.Next() {
		env, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan kubernetes bridge gitops application: %w", scanErr)
		}
		out = append(out, env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kubernetes bridge gitops applications: %w", err)
	}
	return out, nil
}

// cleanKeys trims, drops empty values, dedupes, and sorts, so the bound
// array is deterministic.
func cleanKeys(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// NormalizeHostname folds a hostname to the dns_records_current
// normalized_record_name form: trimmed, lowercased, without a trailing dot.
// It equals clouddns.NormalizeDNSName; a parity test holds them together.
func NormalizeHostname(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// dualstackHostPrefix is the prefix Route 53 alias targets carry for an ELB.
const dualstackHostPrefix = "dualstack."

// NormalizeLoadBalancerHost folds a load balancer hostname to the form the
// bridges compare: NormalizeHostname, then without the dualstack. prefix.
// activeAWSLoadBalancersByHostSQL folds anchors the same way; a parity test
// holds them together.
func NormalizeLoadBalancerHost(host string) string {
	return strings.TrimPrefix(NormalizeHostname(host), dualstackHostPrefix)
}
