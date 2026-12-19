// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const securityAlertReconciliationKeyBatchSize = 500

const columnsPerSecurityAlertReconciliationKeyRow = 5

// SecurityAlertReconciliationKeyBackfillMarker identifies the completed
// security-alert sidecar version the keyed reader requires before it trusts
// the table (the PackageManifestConsumptionKeyBackfillMarker analog, issue
// #10875). The reader uses keys only once this marker is present; until
// then the legacy six-arm query runs verbatim.
const SecurityAlertReconciliationKeyBackfillMarker = "security_alert_reconciliation_keys_v1"

// securityAlertReconciliationFactKinds is the fact-kind surface the keyed
// security-alert reader loads. It must name exactly the kinds in
// listActiveSecurityAlertReconciliationFactsQuery's IN list:
// TestSecurityAlertReconciliationKindFilterMatchesQuery pins both
// directions, because a kind the query reads but the writer skips (or vice
// versa) is a wrong answer in one direction.
var securityAlertReconciliationFactKinds = []string{
	"security_alert.repository_alert",
	"reducer_package_consumption_correlation",
}

func isSecurityAlertReconciliationFactKind(factKind string) bool {
	for _, kind := range securityAlertReconciliationFactKinds {
		if factKind == kind {
			return true
		}
	}
	return false
}

type securityAlertReconciliationKeyRow struct {
	FactID       string
	ScopeID      string
	GenerationID string
	KeyKind      string
	KeyValue     string
}

// securityAlertReconciliationKeyRows derives one exploded row per legacy
// query predicate value, stored verbatim: no trim, no lowercase. The legacy
// arms compare exact values (payload->>'repository_id' = ANY($1),
// ?| on raw array elements), and cleanStringFilterValues trims only the
// filter side, so the sidecar must keep the fact's bytes untouched for the
// keyed reader to select exactly the legacy set. Scalar arms coerce JSON
// scalars the way ->> renders them (numbers and bools become their text
// form, the relationshipReferencePayloadText contract, with floats
// formatted exponent-free as ->> renders them); only null, missing, and
// compound values yield nothing there.
func securityAlertReconciliationKeyRows(envelopes []facts.Envelope) []securityAlertReconciliationKeyRow {
	if len(envelopes) == 0 {
		return nil
	}
	rows := make([]securityAlertReconciliationKeyRow, 0, len(envelopes))
	appendKey := func(envelope facts.Envelope, kind, value string) {
		if value == "" {
			return
		}
		rows = append(rows, securityAlertReconciliationKeyRow{
			FactID:       envelope.FactID,
			ScopeID:      envelope.ScopeID,
			GenerationID: envelope.GenerationID,
			KeyKind:      kind,
			KeyValue:     value,
		})
	}
	// appendExistValues mirrors the ?| operator: an array contributes its
	// string elements, an object contributes its key names, and any other
	// shape contributes nothing.
	appendExistValues := func(envelope facts.Envelope, kind string, value any) {
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				if text, ok := item.(string); ok {
					appendKey(envelope, kind, text)
				}
			}
		case map[string]any:
			for key := range typed {
				appendKey(envelope, kind, key)
			}
		}
	}
	appendScalar := func(envelope facts.Envelope, kind string, value any) {
		if value == nil {
			return
		}
		if text, ok := value.(string); ok {
			appendKey(envelope, kind, text)
			return
		}
		// Coerce JSON scalars the way the legacy scalar arms read them:
		// payload->> renders a JSON number or bool as text, so a numeric
		// or boolean id matches its filter only when the sidecar stores
		// that same text (issue #10875). This is the
		// relationshipReferencePayloadText contract (->> parity), with an
		// exponent-free float rendering: ->> never uses exponent notation
		// (1e21 renders as its full decimal expansion on PostgreSQL
		// 18.6), while fmt.Sprint(float64(20240001)) is "2.0240001e+07"
		// and would still drop the id. Known boundary, pinned by
		// TestSecurityAlertReconciliationKeyRowsCoerceScalarIDsLikeArrowArrow:
		// float64 cannot preserve a scaled lexeme (12345.0 renders "12345"
		// here vs "12345.0" via ->>) nor >2^53 precision. A corpus census
		// over QA (88M facts, every id field of all security-kind facts
		// 100% strings) shows these shapes do not occur in practice, so the
		// coercion is defense-in-depth. Null is absent above; objects and
		// arrays never reach a scalar equality arm, so they yield
		// nothing.
		switch typed := value.(type) {
		case bool:
			appendKey(envelope, kind, strconv.FormatBool(typed))
		case json.Number:
			appendKey(envelope, kind, typed.String())
		case float64:
			appendKey(envelope, kind, strconv.FormatFloat(typed, 'f', -1, 64))
		case float32:
			appendKey(envelope, kind, strconv.FormatFloat(float64(typed), 'f', -1, 32))
		case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
			appendKey(envelope, kind, fmt.Sprint(value))
		}
	}
	for _, envelope := range envelopes {
		if envelope.IsTombstone || !isSecurityAlertReconciliationFactKind(envelope.FactKind) {
			continue
		}
		payload := envelope.Payload
		appendScalar(envelope, "repository", payload["repository_id"])
		appendScalar(envelope, "package", payload["package_id"])
		appendExistValues(envelope, "cve", payload["cve_ids"])
		appendScalar(envelope, "cve", payload["cve_id"])
		appendExistValues(envelope, "advisory", payload["ghsa_ids"])
		appendScalar(envelope, "advisory", payload["advisory_id"])
	}
	return rows
}

// refreshSecurityAlertReconciliationKeys replaces the batch's sidecar rows
// with the freshly derived keys in the same transaction that persists the
// facts. The delete covers every accepted fact id (including tombstones and
// retyped facts), so a fact that stops matching leaves no stale keys.
func refreshSecurityAlertReconciliationKeys(
	ctx context.Context,
	database db.ExecQueryer,
	envelopes []facts.Envelope,
) error {
	if database == nil || len(envelopes) == 0 {
		return nil
	}

	factIDs := acceptedFactIDs(envelopes)
	if len(factIDs) == 0 {
		return nil
	}
	if _, err := database.ExecContext(ctx, deleteSecurityAlertReconciliationKeysSQL, array.StringArray(factIDs)); err != nil {
		return fmt.Errorf("delete security alert reconciliation keys: %w", err)
	}

	rows := securityAlertReconciliationKeyRows(envelopes)
	if len(rows) == 0 {
		return nil
	}
	for start := 0; start < len(rows); start += securityAlertReconciliationKeyBatchSize {
		end := start + securityAlertReconciliationKeyBatchSize
		if end > len(rows) {
			end = len(rows)
		}
		if err := insertSecurityAlertReconciliationKeyBatch(ctx, database, rows[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func insertSecurityAlertReconciliationKeyBatch(
	ctx context.Context,
	database db.ExecQueryer,
	rows []securityAlertReconciliationKeyRow,
) error {
	if len(rows) == 0 {
		return nil
	}
	args := make([]any, 0, len(rows)*columnsPerSecurityAlertReconciliationKeyRow)
	var values strings.Builder
	for i, row := range rows {
		if i > 0 {
			values.WriteString(", ")
		}
		offset := i * columnsPerSecurityAlertReconciliationKeyRow
		fmt.Fprintf(
			&values,
			"($%d, $%d, $%d, $%d, $%d)",
			offset+1,
			offset+2,
			offset+3,
			offset+4,
			offset+5,
		)
		args = append(args, row.FactID, row.ScopeID, row.GenerationID, row.KeyKind, row.KeyValue)
	}
	if _, err := database.ExecContext(ctx, insertSecurityAlertReconciliationKeyPrefix+values.String()+insertSecurityAlertReconciliationKeySuffix, args...); err != nil {
		return fmt.Errorf("insert security alert reconciliation key batch (%d rows): %w", len(rows), err)
	}
	return nil
}

// SecurityAlertReconciliationKeysReady reports whether the keyed
// security-alert reader may use the sidecar: the backfill marker is present.
// Both the writer (per-save refresh) and the backfill write rows, but only
// the marker proves every eligible fact has keys; until then the legacy
// query runs verbatim.
func SecurityAlertReconciliationKeysReady(ctx context.Context, queryer db.Queryer) (bool, error) {
	rows, err := queryer.QueryContext(ctx, securityAlertReconciliationKeysReadySQL, SecurityAlertReconciliationKeyBackfillMarker)
	if err != nil {
		return false, fmt.Errorf("check security alert reconciliation keys readiness: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var ready bool
	if err := rows.Scan(&ready); err != nil {
		return false, fmt.Errorf("scan security alert reconciliation keys readiness: %w", err)
	}
	return ready, rows.Err()
}

const securityAlertReconciliationKeysReadySQL = `
SELECT EXISTS (
    SELECT 1 FROM security_alert_reconciliation_key_backfill_markers WHERE marker_name = $1
)
`

const deleteSecurityAlertReconciliationKeysSQL = `
DELETE FROM security_alert_reconciliation_keys
WHERE fact_id = ANY($1::text[])
`

const insertSecurityAlertReconciliationKeyPrefix = `
INSERT INTO security_alert_reconciliation_keys (
    fact_id, scope_id, generation_id, key_kind, key_value
) VALUES `

const insertSecurityAlertReconciliationKeySuffix = `
ON CONFLICT (fact_id, key_kind, key_value) DO UPDATE SET
    scope_id = EXCLUDED.scope_id,
    generation_id = EXCLUDED.generation_id
`

// securityAlertReconciliationDomainFamilies returns the distinct sorted
// domain families of the two read kinds, derived from
// facts.DomainFamilyForFactKind (#13034). The keyed query renders them as
// the fact.domain_family predicate so a remapping of either kind changes
// the rendered predicate instead of silently pruning the wrong leaf.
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

func securityAlertReconciliationDomainFamilies() ([]string, error) {
	return securityAlertReconciliationDomainFamiliesForKinds(securityAlertReconciliationFactKinds)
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

// listActiveSecurityAlertReconciliationFactsKeyedQuery is the keyed form of
// listActiveSecurityAlertReconciliationFactsQuery (issue #10875, #12901,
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
var listActiveSecurityAlertReconciliationFactsKeyedQuery = fmt.Sprintf(`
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

// SecurityAlertReconciliationKeyOrphanGeneration is one (scope_id, generation_id)
// group of orphan rows in security_alert_reconciliation_keys with no matching
// (fact_id, scope_id, generation_id) row in fact_records.
type SecurityAlertReconciliationKeyOrphanGeneration struct {
	ScopeID      string
	GenerationID string
	OrphanRows   int64
}

const securityAlertReconciliationKeyOrphanCensusSQL = `
SELECT keys.scope_id, keys.generation_id, count(*) AS orphan_rows
FROM security_alert_reconciliation_keys AS keys
WHERE NOT EXISTS (
    SELECT 1 FROM fact_records AS fact
    WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id
)
GROUP BY keys.scope_id, keys.generation_id
ORDER BY keys.scope_id, keys.generation_id
`

const cleanSecurityAlertReconciliationKeyOrphansSQL = `
DELETE FROM security_alert_reconciliation_keys AS keys
WHERE keys.scope_id = $1 AND keys.generation_id = $2 AND NOT EXISTS (
    SELECT 1 FROM fact_records AS fact
    WHERE fact.fact_id = keys.fact_id AND fact.scope_id = keys.scope_id AND fact.generation_id = keys.generation_id
)
`

// SecurityAlertReconciliationKeyOrphanCensus returns one row per
// (scope_id, generation_id) that holds security_alert_reconciliation_keys rows
// with no matching (fact_id, scope_id, generation_id) in fact_records, using
// the same triple anti-join as factkeys.OrphanCensusSQL.
func SecurityAlertReconciliationKeyOrphanCensus(
	ctx context.Context,
	queryer db.Queryer,
) ([]SecurityAlertReconciliationKeyOrphanGeneration, error) {
	rows, err := queryer.QueryContext(ctx, securityAlertReconciliationKeyOrphanCensusSQL)
	if err != nil {
		return nil, fmt.Errorf("security alert reconciliation key orphan census: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var groups []SecurityAlertReconciliationKeyOrphanGeneration
	for rows.Next() {
		var group SecurityAlertReconciliationKeyOrphanGeneration
		if err := rows.Scan(&group.ScopeID, &group.GenerationID, &group.OrphanRows); err != nil {
			return nil, fmt.Errorf("scan security alert reconciliation key orphan census: %w", err)
		}
		groups = append(groups, group)
	}
	return groups, rows.Err()
}

// CleanSecurityAlertReconciliationKeyOrphans deletes orphan rows of one
// (scope_id, generation_id) from security_alert_reconciliation_keys using the
// same (fact_id, scope_id, generation_id) anti-join as factkeys.OrphanCleanupSQL,
// preserving every live key of the generation.
func CleanSecurityAlertReconciliationKeyOrphans(
	ctx context.Context,
	exec db.Executor,
	scopeID, generationID string,
) (int64, error) {
	result, err := exec.ExecContext(ctx, cleanSecurityAlertReconciliationKeyOrphansSQL, scopeID, generationID)
	if err != nil {
		return 0, fmt.Errorf("clean security alert reconciliation key orphans (%s/%s): %w", scopeID, generationID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count cleaned security alert reconciliation key orphans (%s/%s): %w", scopeID, generationID, err)
	}
	return affected, nil
}

// securityAlertReconciliationKeyedLimit returns the single-pass keyed cap:
// remaining call budget plus one truncation-probe row, clamped at >= 1.
func securityAlertReconciliationKeyedLimit(tracker *supplyChainImpactSupportsCallTracker) int {
	remaining := max(tracker.max-tracker.delivered, 0)
	return remaining + 1
}

// listActiveSecurityAlertReconciliationFactsPageKeyed runs one fact page and
// reports whether the keyed statement ran (capped at keyedLimit); the legacy
// fallback always pages at listFactsByKindPageSize (#10875, #13034).
func (s FactStore) listActiveSecurityAlertReconciliationFactsPageKeyed(
	ctx context.Context, filter securityalert.SecurityAlertReconciliationFactFilter, cursorFactID string, keyedLimit int,
) ([]facts.Envelope, bool, error) {
	query, keyed, limit := listActiveSecurityAlertReconciliationFactsQuery, false, listFactsByKindPageSize
	if ready, err := SecurityAlertReconciliationKeysReady(ctx, s.database); err != nil {
		log.Printf("event_name=security_alert_reconciliation_keys.readiness_probe_failed error=%q repository_filters=%d package_filters=%d cve_filters=%d ghsa_filters=%d",
			err, len(filter.RepositoryIDs), len(filter.PackageIDs), len(filter.CVEIDs), len(filter.GHSAIDs))
	} else if ready {
		query, keyed, limit = listActiveSecurityAlertReconciliationFactsKeyedQuery, true, keyedLimit
	}
	rows, err := s.database.QueryContext(ctx, query, filter.RepositoryIDs, filter.PackageIDs, filter.CVEIDs, filter.GHSAIDs, cursorFactID, limit)
	if err != nil {
		return nil, false, fmt.Errorf("list active security alert reconciliation facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var loaded []facts.Envelope
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, false, fmt.Errorf("list active security alert reconciliation facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("list active security alert reconciliation facts: %w", err)
	}
	return loaded, keyed, nil
}
