// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	alertmatch "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity/alert"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const securityAlertReconciliationKeyBatchSize = 500

const columnsPerSecurityAlertReconciliationKeyRow = 5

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

// securityAlertReconciliationKeyedLimit returns the single-pass keyed cap:
// remaining call budget plus one truncation-probe row, clamped at >= 1.
func securityAlertReconciliationKeyedLimit(tracker *supplyChainImpactSupportsCallTracker) int {
	remaining := max(tracker.Max-tracker.Delivered, 0)
	return remaining + 1
}

// listActiveSecurityAlertReconciliationFactsPageKeyed runs the keyed
// security-alert reconciliation fact statement unconditionally (capped at
// keyedLimit) after retirement of the one-shot backfill loop (#12922, #13034).
func (s FactStore) listActiveSecurityAlertReconciliationFactsPageKeyed(
	ctx context.Context, filter alertmatch.SecurityAlertReconciliationFactFilter, cursorFactID string, keyedLimit int,
) ([]facts.Envelope, error) {
	rows, err := s.database.QueryContext(ctx, listActiveSecurityAlertReconciliationFactsKeyedQuery, filter.RepositoryIDs, filter.PackageIDs, filter.CVEIDs, filter.GHSAIDs, cursorFactID, keyedLimit)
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

const (
	retiredSecurityAlertKeyBackfillMarkerName = "security_alert_reconciliation_keys_v1"

	// securityAlertReconciliationUnconvergedQuery reports whether a cluster
	// skipped the pre-retirement upgrade hop: the retired v1 marker is absent
	// while at least one active fact whose payload derives at least one key
	// row (the securityAlertReconciliationKeyRows contract) has none.
	// Identifier-less facts derive zero rows by design and never flag.
	// Completed databases short-circuit on the 1-row primary-key marker
	// table: CASE only evaluates the census branch when the marker is
	// absent (#12922).
	securityAlertReconciliationUnconvergedQuery = `
SELECT CASE WHEN EXISTS (
    SELECT 1
    FROM security_alert_reconciliation_key_backfill_markers
    WHERE marker_name = $1
) THEN FALSE ELSE EXISTS (
    SELECT 1
    FROM fact_records AS f
    WHERE f.fact_kind IN ('security_alert.repository_alert', 'reducer_package_consumption_correlation')
      AND f.is_tombstone = FALSE
      AND (
          (jsonb_typeof(f.payload->'repository_id') IN ('string', 'number', 'boolean') AND f.payload->>'repository_id' <> '')
          OR (jsonb_typeof(f.payload->'package_id') IN ('string', 'number', 'boolean') AND f.payload->>'package_id' <> '')
          OR (jsonb_typeof(f.payload->'cve_id') IN ('string', 'number', 'boolean') AND f.payload->>'cve_id' <> '')
          OR (jsonb_typeof(f.payload->'advisory_id') IN ('string', 'number', 'boolean') AND f.payload->>'advisory_id' <> '')
          OR (jsonb_typeof(f.payload->'cve_ids') = 'object' AND f.payload->'cve_ids' <> '{}'::jsonb)
          OR (jsonb_typeof(f.payload->'cve_ids') = 'array' AND EXISTS (
              SELECT 1 FROM jsonb_array_elements(f.payload->'cve_ids') AS elem
              WHERE jsonb_typeof(elem) = 'string' AND elem #>> '{}' <> ''
          ))
          OR (jsonb_typeof(f.payload->'ghsa_ids') = 'object' AND f.payload->'ghsa_ids' <> '{}'::jsonb)
          OR (jsonb_typeof(f.payload->'ghsa_ids') = 'array' AND EXISTS (
              SELECT 1 FROM jsonb_array_elements(f.payload->'ghsa_ids') AS elem
              WHERE jsonb_typeof(elem) = 'string' AND elem #>> '{}' <> ''
          ))
      )
      AND NOT EXISTS (
          SELECT 1
          FROM security_alert_reconciliation_keys AS k
          WHERE k.fact_id = f.fact_id
      )
) END`

	// relationshipReferenceKeysUnconvergedQuery probes the migration 490
	// partial index (WHERE keys_version < 3) in O(1) to detect any row that
	// has not converged to keys_version >= 3 before the backfill loop retired.
	relationshipReferenceKeysUnconvergedQuery = `
SELECT EXISTS (
    SELECT 1
    FROM relationship_reference_candidate_keys
    WHERE keys_version < 3
    LIMIT 1
)`
)

// RetiredKeyBackfillConvergence summarizes whether either retired one-shot key
// sidecar backfill (#12922) still has unconverged rows on this database.
type RetiredKeyBackfillConvergence struct {
	AlertReconciliationUnconverged   bool
	RelationshipReferenceUnconverged bool
}

// CheckRetiredKeyBackfillConvergence runs the two O(1)-bounded convergence
// probes for the retired alert-reconciliation and relationship-reference key
// backfills (#12922) so reducer startup surfaces skipped intermediate upgrades.
func CheckRetiredKeyBackfillConvergence(ctx context.Context, queryer db.Queryer) (RetiredKeyBackfillConvergence, error) {
	var status RetiredKeyBackfillConvergence
	alertUnconverged, err := scanSingleBoolQuery(ctx, queryer, securityAlertReconciliationUnconvergedQuery, retiredSecurityAlertKeyBackfillMarkerName)
	if err != nil {
		return status, fmt.Errorf("check security alert reconciliation key convergence: %w", err)
	}
	relRefUnconverged, err := scanSingleBoolQuery(ctx, queryer, relationshipReferenceKeysUnconvergedQuery)
	if err != nil {
		return status, fmt.Errorf("check relationship reference key convergence: %w", err)
	}
	status.AlertReconciliationUnconverged = alertUnconverged
	status.RelationshipReferenceUnconverged = relRefUnconverged
	return status, nil
}

func scanSingleBoolQuery(ctx context.Context, queryer db.Queryer, query string, args ...any) (bool, error) {
	var zero bool
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return zero, err
	}
	defer func() { _ = rows.Close() }()
	var value bool
	if rows.Next() {
		if err := rows.Scan(&value); err != nil {
			return zero, err
		}
	}
	if err := rows.Err(); err != nil {
		return zero, err
	}
	return value, nil
}
