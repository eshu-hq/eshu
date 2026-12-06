// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package index

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	deleteVulnCatalogPackageIndexSQL = `
DELETE FROM vuln_catalog_package_index
WHERE scope_id = $1 AND generation_id = $2`

	insertVulnCatalogPackageIndexSQL = `
INSERT INTO vuln_catalog_package_index (
    scope_id, generation_id, fact_id, cve_id, advisory_id,
    key_kind, ecosystem, lookup_key, source, updated_at
)
SELECT
    $1, $2, t.fact_id, t.cve_id, t.advisory_id,
    t.key_kind, t.ecosystem, t.lookup_key, t.source, NOW()
FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::text[], $9::text[])
    AS t(fact_id, cve_id, advisory_id, key_kind, ecosystem, lookup_key, source)
ORDER BY t.fact_id, t.key_kind, t.ecosystem, t.lookup_key
ON CONFLICT (scope_id, generation_id, fact_id, key_kind, ecosystem, lookup_key) DO UPDATE SET
    cve_id      = EXCLUDED.cve_id,
    advisory_id = EXCLUDED.advisory_id,
    source      = EXCLUDED.source,
    updated_at  = NOW()`

	deleteVulnCatalogCPEIndexSQL = `
DELETE FROM vuln_catalog_cpe_index
WHERE scope_id = $1 AND generation_id = $2`

	insertVulnCatalogCPEIndexSQL = `
INSERT INTO vuln_catalog_cpe_index (
    scope_id, generation_id, fact_id, cve_id, advisory_id,
    cpe_product_key, criteria, unbounded_wildcard, updated_at
)
SELECT
    $1, $2, t.fact_id, t.cve_id, t.advisory_id,
    t.cpe_product_key, t.criteria, t.unbounded_wildcard, NOW()
FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::text[], $8::boolean[])
    AS t(fact_id, cve_id, advisory_id, cpe_product_key, criteria, unbounded_wildcard)
ORDER BY t.fact_id, t.cpe_product_key
ON CONFLICT (scope_id, generation_id, fact_id, cpe_product_key) DO UPDATE SET
    cve_id             = EXCLUDED.cve_id,
    advisory_id        = EXCLUDED.advisory_id,
    criteria           = EXCLUDED.criteria,
    unbounded_wildcard = EXCLUDED.unbounded_wildcard,
    updated_at         = NOW()`

	matchVulnCatalogPackageIndexSQL = `
SELECT DISTINCT idx.fact_id, idx.scope_id, idx.generation_id, idx.cve_id, idx.advisory_id
FROM unnest($1::text[], $2::text[], $3::text[]) AS q(key_kind, ecosystem, lookup_key)
JOIN vuln_catalog_package_index AS idx
  ON idx.key_kind = q.key_kind
 AND idx.ecosystem = q.ecosystem
 AND idx.lookup_key = q.lookup_key
JOIN ingestion_scopes AS s
  ON s.scope_id = idx.scope_id
 AND s.active_generation_id = idx.generation_id
 AND s.status = 'active'
ORDER BY idx.fact_id`

	matchVulnCatalogCPEIndexSQL = `
SELECT DISTINCT idx.fact_id, idx.scope_id, idx.generation_id, idx.cve_id, idx.advisory_id
FROM unnest($1::text[]) AS q(cpe_product_key)
JOIN vuln_catalog_cpe_index AS idx
  ON idx.cpe_product_key = q.cpe_product_key
 AND NOT idx.unbounded_wildcard
JOIN ingestion_scopes AS s
  ON s.scope_id = idx.scope_id
 AND s.active_generation_id = idx.generation_id
 AND s.status = 'active'
ORDER BY idx.fact_id`

	loadFactsByIDsSQL = `SELECT` + factEnvelopeColumns + `
FROM fact_records AS fact
WHERE fact.fact_id = ANY($1::text[])
  AND fact.is_tombstone = FALSE
ORDER BY fact.fact_id`

	loadSiblingCVEFactsSQL = `SELECT` + factEnvelopeColumns + `
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
  AND fact.fact_kind = 'vulnerability.cve'
  AND fact.is_tombstone = FALSE
  AND (
      COALESCE(fact.payload->>'cve_id', '') = ANY($3::text[])
      OR COALESCE(fact.payload->>'advisory_id', '') = ANY($4::text[])
  )
ORDER BY fact.fact_id`
)

// SyncVulnCatalogIndex atomically replaces vuln_catalog_package_index and
// vuln_catalog_cpe_index rows for one (scopeID, generationID).
func (s Store) SyncVulnCatalogIndex(
	ctx context.Context,
	scopeID, generationID string,
	pkgKeys []supplychaincore.VulnCatalogPackageKey,
	cpeKeys []supplychaincore.VulnCatalogCPEKey,
) (written, deleted int64, err error) {
	if s.DB == nil {
		return 0, 0, errors.New("catalog/asset index store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return 0, 0, errors.New("scope_id and generation_id are required")
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return 0, 0, errors.New("catalog/asset index store requires a transaction beginner")
	}
	started := time.Now()
	tx, err := beginner.Begin(ctx)
	if err != nil {
		s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetVulnCatalog, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
		return 0, 0, fmt.Errorf("begin vuln catalog index sync tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if res, execErr := tx.ExecContext(ctx, deleteVulnCatalogPackageIndexSQL, scopeID, generationID); execErr != nil {
		s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetVulnCatalog, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
		return 0, 0, fmt.Errorf("delete vuln_catalog_package_index: %w", execErr)
	} else if n, _ := res.RowsAffected(); n > 0 {
		deleted += n
	}
	if res, execErr := tx.ExecContext(ctx, deleteVulnCatalogCPEIndexSQL, scopeID, generationID); execErr != nil {
		s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetVulnCatalog, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
		return 0, 0, fmt.Errorf("delete vuln_catalog_cpe_index: %w", execErr)
	} else if n, _ := res.RowsAffected(); n > 0 {
		deleted += n
	}

	if len(pkgKeys) > 0 {
		factIDs := make([]string, len(pkgKeys))
		cveIDs := make([]string, len(pkgKeys))
		advIDs := make([]string, len(pkgKeys))
		kinds := make([]string, len(pkgKeys))
		ecos := make([]string, len(pkgKeys))
		keys := make([]string, len(pkgKeys))
		sources := make([]string, len(pkgKeys))
		for i, k := range pkgKeys {
			factIDs[i] = k.FactID
			cveIDs[i] = k.CVEID
			advIDs[i] = k.AdvisoryID
			kinds[i] = k.KeyKind
			ecos[i] = k.Ecosystem
			keys[i] = k.LookupKey
			sources[i] = k.Source
		}
		res, execErr := tx.ExecContext(ctx, insertVulnCatalogPackageIndexSQL,
			scopeID, generationID,
			array.Of(factIDs), array.Of(cveIDs), array.Of(advIDs),
			array.Of(kinds), array.Of(ecos), array.Of(keys), array.Of(sources),
		)
		if execErr != nil {
			s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetVulnCatalog, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
			return 0, 0, fmt.Errorf("upsert vuln_catalog_package_index: %w", execErr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			written += n
		}
	}

	if len(cpeKeys) > 0 {
		factIDs := make([]string, len(cpeKeys))
		cveIDs := make([]string, len(cpeKeys))
		advIDs := make([]string, len(cpeKeys))
		products := make([]string, len(cpeKeys))
		criteria := make([]string, len(cpeKeys))
		unbounded := make([]bool, len(cpeKeys))
		for i, k := range cpeKeys {
			factIDs[i] = k.FactID
			cveIDs[i] = k.CVEID
			advIDs[i] = k.AdvisoryID
			products[i] = k.CPEProductKey
			criteria[i] = k.Criteria
			unbounded[i] = k.UnboundedWildcard
		}
		res, execErr := tx.ExecContext(ctx, insertVulnCatalogCPEIndexSQL,
			scopeID, generationID,
			array.Of(factIDs), array.Of(cveIDs), array.Of(advIDs),
			array.Of(products), array.Of(criteria), formatBoolArray(unbounded),
		)
		if execErr != nil {
			s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetVulnCatalog, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
			return 0, 0, fmt.Errorf("upsert vuln_catalog_cpe_index: %w", execErr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			written += n
		}
	}

	if err := tx.Commit(); err != nil {
		s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetVulnCatalog, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeError, 1)
		return 0, 0, fmt.Errorf("commit vuln catalog index sync tx: %w", err)
	}
	s.Instruments.RecordSupplyChainImpactCatalogIndexSyncDuration(ctx, telemetry.SupplyChainImpactCatalogIndexTargetVulnCatalog, time.Since(started))
	s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetVulnCatalog, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeWritten, written)
	s.Instruments.RecordSupplyChainImpactCatalogIndexSyncRows(ctx, telemetry.SupplyChainImpactCatalogIndexTargetVulnCatalog, telemetry.SupplyChainImpactCatalogIndexSyncOutcomeDeleted, deleted)
	return written, deleted, nil
}

type matchedCatalogRow struct {
	factID       string
	scopeID      string
	generationID string
	cveID        string
	advisoryID   string
}

// LoadMatchingCatalogEnvelopes queries active vuln_catalog_package_index and
// vuln_catalog_cpe_index rows matching depKeys / cpeKeys and loads the matching
// vulnerability.affected_package, vulnerability.affected_product, and sibling
// vulnerability.cve envelopes.
func (s Store) LoadMatchingCatalogEnvelopes(
	ctx context.Context,
	depKeys []supplychaincore.AssetDependencyKey,
	cpeKeys []supplychaincore.AssetCPEKey,
) ([]facts.Envelope, error) {
	if s.DB == nil {
		return nil, errors.New("catalog/asset index store database is required")
	}
	if len(depKeys) == 0 && len(cpeKeys) == 0 {
		return nil, nil
	}
	var matched []matchedCatalogRow
	if len(depKeys) > 0 {
		kinds := make([]string, len(depKeys))
		ecos := make([]string, len(depKeys))
		keys := make([]string, len(depKeys))
		for i, k := range depKeys {
			kinds[i] = k.KeyKind
			ecos[i] = k.Ecosystem
			keys[i] = k.LookupKey
		}
		rows, err := s.DB.QueryContext(ctx, matchVulnCatalogPackageIndexSQL, array.Of(kinds), array.Of(ecos), array.Of(keys))
		if err != nil {
			return nil, fmt.Errorf("match vuln_catalog_package_index: %w", err)
		}
		pkgMatched, err := scanMatchedCatalogRows(rows)
		if err != nil {
			return nil, err
		}
		matched = append(matched, pkgMatched...)
	}
	if len(cpeKeys) > 0 {
		prodSet := make(map[string]struct{}, len(cpeKeys))
		for _, k := range cpeKeys {
			if pk := strings.TrimSpace(k.CPEProductKey); pk != "" {
				prodSet[pk] = struct{}{}
			}
		}
		if len(prodSet) > 0 {
			prods := make([]string, 0, len(prodSet))
			for pk := range prodSet {
				prods = append(prods, pk)
			}
			sort.Strings(prods)
			rows, err := s.DB.QueryContext(ctx, matchVulnCatalogCPEIndexSQL, array.Of(prods))
			if err != nil {
				return nil, fmt.Errorf("match vuln_catalog_cpe_index: %w", err)
			}
			cpeMatched, err := scanMatchedCatalogRows(rows)
			if err != nil {
				return nil, err
			}
			matched = append(matched, cpeMatched...)
		}
	}
	if len(matched) == 0 {
		return nil, nil
	}

	factIDSet := make(map[string]struct{}, len(matched))
	type scopeGen struct{ scopeID, genID string }
	type pairIDs struct {
		cves map[string]struct{}
		advs map[string]struct{}
	}
	byScopeGen := make(map[scopeGen]*pairIDs)
	for _, m := range matched {
		factIDSet[m.factID] = struct{}{}
		sg := scopeGen{m.scopeID, m.generationID}
		p := byScopeGen[sg]
		if p == nil {
			p = &pairIDs{cves: make(map[string]struct{}), advs: make(map[string]struct{})}
			byScopeGen[sg] = p
		}
		if m.cveID != "" {
			p.cves[m.cveID] = struct{}{}
			p.advs[m.cveID] = struct{}{}
		}
		if m.advisoryID != "" {
			p.advs[m.advisoryID] = struct{}{}
			p.cves[m.advisoryID] = struct{}{}
		}
	}

	factIDs := make([]string, 0, len(factIDSet))
	for id := range factIDSet {
		factIDs = append(factIDs, id)
	}
	sort.Strings(factIDs)
	envelopes, err := queryFactEnvelopes(ctx, s.DB, loadFactsByIDsSQL, array.Of(factIDs))
	if err != nil {
		return nil, fmt.Errorf("load matched catalog affected facts: %w", err)
	}

	seen := make(map[string]struct{}, len(envelopes))
	for _, env := range envelopes {
		seen[env.FactID] = struct{}{}
	}
	scopeGens := make([]scopeGen, 0, len(byScopeGen))
	for sg := range byScopeGen {
		scopeGens = append(scopeGens, sg)
	}
	sort.Slice(scopeGens, func(i, j int) bool {
		if scopeGens[i].scopeID != scopeGens[j].scopeID {
			return scopeGens[i].scopeID < scopeGens[j].scopeID
		}
		return scopeGens[i].genID < scopeGens[j].genID
	})
	for _, sg := range scopeGens {
		p := byScopeGen[sg]
		cves := sortedSetSlice(p.cves)
		advs := sortedSetSlice(p.advs)
		if len(cves) == 0 && len(advs) == 0 {
			continue
		}
		cveEnvs, err := queryFactEnvelopes(ctx, s.DB, loadSiblingCVEFactsSQL, sg.scopeID, sg.genID, array.Of(cves), array.Of(advs))
		if err != nil {
			return nil, fmt.Errorf("load sibling vulnerability.cve facts for %s/%s: %w", sg.scopeID, sg.genID, err)
		}
		for _, env := range cveEnvs {
			if _, dup := seen[env.FactID]; dup {
				continue
			}
			seen[env.FactID] = struct{}{}
			envelopes = append(envelopes, env)
		}
	}
	return envelopes, nil
}

func scanMatchedCatalogRows(rows db.Rows) ([]matchedCatalogRow, error) {
	defer func() { _ = rows.Close() }()
	var out []matchedCatalogRow
	for rows.Next() {
		var r matchedCatalogRow
		if err := rows.Scan(&r.factID, &r.scopeID, &r.generationID, &r.cveID, &r.advisoryID); err != nil {
			return nil, fmt.Errorf("scan matched catalog index row: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate matched catalog index rows: %w", err)
	}
	return out, nil
}

func queryFactEnvelopes(ctx context.Context, q db.Queryer, query string, args ...any) ([]facts.Envelope, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []facts.Envelope
	for rows.Next() {
		env, err := scanFactEnvelope(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, env)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func sortedSetSlice(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func formatBoolArray(values []bool) string {
	if len(values) == 0 {
		return "{}"
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, v := range values {
		if i > 0 {
			b.WriteByte(',')
		}
		if v {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	}
	b.WriteByte('}')
	return b.String()
}
