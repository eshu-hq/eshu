// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// FindPackageHolderCandidatesQuery returns the active affected-package
// identities, outside the asking scope, whose folded ecosystem spelling is one
// of $1 (every alias of the requested ecosystems, see ecosystemSpellings): the
// #9874 package-keyed holder read. Active scopes are materialized first and
// probed per (scope_id, active_generation_id) through an OFFSET 0 LATERAL
// (#10643 Stage 1) so PostgreSQL executes a Nested Loop over active scopes into
// fact_records_vuln_pkg_eco_scope_gen_active_idx (migration 347) and never
// scans superseded generations or spills a Merge Join sort across retained
// generations (proven live on QA npm: >25,000 ms timeout -> 4,701 ms cold /
// 227.7 ms warm). The folded ecosystem expression is byte-identical to
// fact_records_vuln_pkg_eco_scope_gen_active_idx so all three columns
// (ecosystem, scope_id, generation_id) ride as Index Cond. The handler matches
// names with the findings pass's own consumption-key join, so this read stays a
// coarse prefilter and never under-matches a name spelling. There is no
// DISTINCT and no ORDER BY on purpose: the text sort was most of the statement
// at 10x; the store dedupes.
//
// It is exported so the #11376/#10643 plan pin explains the shipped text
// instead of a hand-frozen copy, which would drift and go false-green.
const FindPackageHolderCandidatesQuery = `
WITH active_scopes AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id
    FROM ingestion_scopes AS scope
    WHERE scope.active_generation_id IS NOT NULL
      AND scope.scope_id <> $2
),
ecos(eco) AS MATERIALIZED (
    SELECT DISTINCT e
    FROM unnest($1::text[]) AS t(e)
    WHERE e IS NOT NULL
)
SELECT fact.scope_id,
       COALESCE(fact.payload->>'ecosystem', ''),
       COALESCE(fact.payload->>'package_name', ''),
       COALESCE(fact.payload->>'purl', ''),
       COALESCE(fact.payload->>'package_id', '')
FROM active_scopes AS scope
CROSS JOIN ecos
CROSS JOIN LATERAL (
    SELECT fact.scope_id, fact.payload
    FROM fact_records AS fact
    WHERE fact.fact_kind = 'vulnerability.affected_package'
      AND fact.domain_family = 'supply_chain'
      AND fact.is_tombstone = FALSE
      AND (LOWER(BTRIM(fact.payload->>'ecosystem') COLLATE "C") COLLATE "default") = ecos.eco
      AND fact.scope_id = scope.scope_id
      AND fact.generation_id = scope.active_generation_id
    OFFSET 0
) AS fact
`

// findAlertHolderCandidatesQuery returns the active repository-alert
// identities (#10061), outside the asking scope, whose payload repository_id
// is one of $1: the security-alert arm of the package-keyed holder read. The
// repository predicate is the leading expression of
// fact_records_security_alert_repository_lookup_idx (migration 003), so the
// read seeks the generation repository's alerts and joins to the active
// generation afterwards; no migration is needed. Alerts a provider already
// closed (provider_state dismissed, auto_dismissed, or fixed — only the
// provider-state subset of what securityAlertCanSeedImpact refuses to seed
// a finding from) are left out:
// reopening their scope could not change a finding. Shape matches
// FindPackageHolderCandidatesQuery (same five identity columns, no DISTINCT,
// no ORDER BY; the store dedupes), and the handler matches names with the
// findings pass's own consumption-key join, so an alert for an unchanged
// package of the same repository is filtered there, not here.
//
// Performance Evidence: (#10061)
// (threshold stated before the probe there).
const findAlertHolderCandidatesQuery = `
SELECT fact.scope_id,
       COALESCE(fact.payload->>'ecosystem', ''),
       COALESCE(fact.payload->>'package_name', ''),
       COALESCE(fact.payload->>'purl', ''),
       COALESCE(fact.payload->>'package_id', '')
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
WHERE fact.fact_kind = 'security_alert.repository_alert'
  AND fact.domain_family = 'supply_chain'
  AND fact.is_tombstone = FALSE
  AND fact.scope_id <> $2
  AND fact.payload->>'repository_id' = ANY($1::text[])
  AND LOWER(BTRIM(COALESCE(fact.payload->>'provider_state', ''))) NOT IN ('dismissed', 'auto_dismissed', 'fixed')
`

// FindPackageHolderCandidates returns the active package-holder identities
// outside ownScopeID the query selects, deduplicated: affected-package rows
// in the query ecosystems, plus repository-alert rows for the query
// repositories. It runs as one read-only transaction under the holder-read
// statement timeout and fails with contractsupply.ErrFanOutReadTimeout when
// the timeout fires. An empty query returns nothing without touching the
// database.
func (s SupplyChainImpactFanOutStore) FindPackageHolderCandidates(
	ctx context.Context,
	ownScopeID string,
	query contractsupply.PackageHolderQuery,
) ([]contractsupply.PackageHolderCandidate, error) {
	folded := ecosystemSpellings(query.Ecosystems)
	repositories := uniqueNonEmptyStrings(query.RepositoryIDs)
	if len(folded) == 0 && len(repositories) == 0 {
		return nil, nil
	}
	tx, err := s.beginBoundedRead(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	seen := map[contractsupply.PackageHolderCandidate]struct{}{}
	var out []contractsupply.PackageHolderCandidate
	collect := func(statement string, keys []string) error {
		rows, err := tx.QueryContext(ctx, statement, keys, ownScopeID)
		if err != nil {
			return classifyFanOutReadError(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var candidate contractsupply.PackageHolderCandidate
			if err := rows.Scan(&candidate.ScopeID, &candidate.Ecosystem, &candidate.PackageName,
				&candidate.PURL, &candidate.PackageID); err != nil {
				return fmt.Errorf("scan supply chain impact package holder: %w", err)
			}
			if _, dup := seen[candidate]; dup {
				continue
			}
			seen[candidate] = struct{}{}
			out = append(out, candidate)
		}
		if err := rows.Err(); err != nil {
			return classifyFanOutReadError(err)
		}
		return nil
	}
	if len(folded) > 0 {
		if err := collect(FindPackageHolderCandidatesQuery, folded); err != nil {
			return nil, err
		}
	}
	if len(repositories) > 0 {
		if err := collect(findAlertHolderCandidatesQuery, repositories); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ecosystemSpellings expands each requested ecosystem to every spelling
// packageidentity.NormalizeEcosystem maps to the same canonical ecosystem.
// Sources store raw spellings (go, packagist, gem), and the handler's
// consumption-key join normalizes them, so binding
// only the canonical name would under-match (#9874 F1). An unknown ecosystem
// contributes nothing: the join could not match it either.
func ecosystemSpellings(ecosystems []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, ecosystem := range ecosystems {
		for _, spelling := range packageidentity.EcosystemAliases(packageidentity.Ecosystem(ecosystem)) {
			if _, dup := seen[spelling]; !dup {
				seen[spelling] = struct{}{}
				out = append(out, spelling)
			}
		}
	}
	return out
}

// beginBoundedRead opens the read-only transaction every #9874 read runs in,
// with the holder-read statement timeout scoped to it, the same shape
// readScopeIDs uses for the CVE-keyed reads.
func (s SupplyChainImpactFanOutStore) beginBoundedRead(ctx context.Context) (db.Transaction, error) {
	if s.Beginner == nil {
		return nil, errors.New("supply chain impact fan-out beginner is required")
	}
	timeout := s.ReadTimeout
	if timeout <= 0 {
		timeout = supplyChainImpactFanOutReadTimeout
	}
	tx, err := s.Beginner.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin supply chain impact fan-out read: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "SET TRANSACTION READ ONLY"); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("set supply chain impact fan-out read read-only: %w", err)
	}
	rows, err := tx.QueryContext(ctx, setSupplyChainImpactFanOutReadTimeoutQuery, fmt.Sprintf("%dms", timeout.Milliseconds()))
	if err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("set supply chain impact fan-out read timeout: %w", err)
	}
	_ = rows.Close()
	return tx, nil
}

// SBOMComponentCPEProductKeyExpr is the IMMUTABLE PostgreSQL expression that
// extracts the canonical lowercase CPE 2.3 (part:vendor:product) key from
// fact.payload->>'cpe' (#11743). Byte-identical (modulo fact. qualifier) to the
// leading expression of fact_records_sbom_component_cpe_product_idx (migration
// 374) so PostgreSQL proves the partial index under both custom and generic
// plans. Exported so the plan-parity and live-EXPLAIN tests pin the shipped
// text directly.
const SBOMComponentCPEProductKeyExpr = `((CASE
            WHEN strpos(fact.payload->>'cpe', '\') = 0 THEN
                CASE WHEN lower(left(btrim(fact.payload->>'cpe'), 8) COLLATE "C") = 'cpe:2.3:'
                     THEN lower(split_part(btrim(fact.payload->>'cpe'), ':', 3) || ':' || split_part(btrim(fact.payload->>'cpe'), ':', 4) || ':' || split_part(btrim(fact.payload->>'cpe'), ':', 5) COLLATE "C")
                END
            ELSE substring(lower(btrim(fact.payload->>'cpe') COLLATE "C") FROM '^cpe:2\.3:((?:\\.|[^:\\])+:(?:\\.|[^:\\])+:(?:\\.|[^:\\])+):')
        END) COLLATE "default")`

// FindSBOMProductHolderCandidatesQuery returns active sbom.component tuples
// (scope_id, cpe, version, purl) outside ownScopeID ($2) whose CPE 2.3
// (part:vendor:product) key is in $1 (#11743 Candidate 2b). Both CTEs are
// MATERIALIZED so fact_records is probed solely through
// fact_records_sbom_component_cpe_product_idx and the active-generation check
// runs once per distinct (scope_id, generation_id) pair rather than once per
// component row. Exported so plan-shape tests explain the shipped constant.
const FindSBOMProductHolderCandidatesQuery = `
WITH candidate AS MATERIALIZED (
    SELECT fact.scope_id,
           fact.generation_id,
           COALESCE(fact.payload->>'cpe', '') AS cpe,
           COALESCE(fact.payload->>'version', '') AS version,
           COALESCE(fact.payload->>'purl', '') AS purl
    FROM fact_records AS fact
    WHERE fact.fact_kind = 'sbom.component'
      AND fact.domain_family = 'supply_chain'
      AND fact.is_tombstone = FALSE
      AND COALESCE(fact.payload->>'cpe', '') <> ''
      AND fact.scope_id <> $2
      AND ` + SBOMComponentCPEProductKeyExpr + ` = ANY($1::text[])
),
active AS MATERIALIZED (
    SELECT scope.scope_id, scope.active_generation_id
    FROM (SELECT DISTINCT candidate.scope_id, candidate.generation_id FROM candidate) AS pair
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = pair.scope_id
     AND scope.active_generation_id = pair.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = pair.scope_id
     AND generation.generation_id = pair.generation_id
    WHERE generation.status = 'active'
)
SELECT DISTINCT candidate.scope_id,
                candidate.cpe,
                candidate.version,
                candidate.purl
FROM candidate
JOIN active
  ON active.scope_id = candidate.scope_id
 AND active.active_generation_id = candidate.generation_id
`

// Compile-time pin ensuring SupplyChainImpactFanOutStore implements the
// optional SBOMProductHolderReader port asserted by the handler (#11743).
var _ contractsupply.SBOMProductHolderReader = SupplyChainImpactFanOutStore{}

// FindSBOMProductHolderCandidates returns active sbom.component candidates
// outside ownScopeID whose CPE 2.3 (part:vendor:product) key matches any entry
// in productKeys (#11743). Runs as one bounded read-only transaction under the
// holder-read statement timeout.
func (s SupplyChainImpactFanOutStore) FindSBOMProductHolderCandidates(
	ctx context.Context,
	ownScopeID string,
	productKeys []string,
) ([]contractsupply.SBOMProductHolderCandidate, error) {
	keys := uniqueNonEmptyStrings(productKeys)
	if len(keys) == 0 {
		return nil, nil
	}
	tx, err := s.beginBoundedRead(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, FindSBOMProductHolderCandidatesQuery, keys, ownScopeID)
	if err != nil {
		return nil, classifyFanOutReadError(err)
	}
	defer func() { _ = rows.Close() }()
	var out []contractsupply.SBOMProductHolderCandidate
	for rows.Next() {
		var cand contractsupply.SBOMProductHolderCandidate
		if err := rows.Scan(&cand.ScopeID, &cand.CPE, &cand.Version, &cand.PURL); err != nil {
			return nil, fmt.Errorf("scan supply chain impact sbom product holder: %w", err)
		}
		out = append(out, cand)
	}
	if err := rows.Err(); err != nil {
		return nil, classifyFanOutReadError(err)
	}
	return out, nil
}
