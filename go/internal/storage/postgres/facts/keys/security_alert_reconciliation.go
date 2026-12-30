// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factkeys

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
)

const (
	securityAlertReconciliationKeyBatchSize     = 500
	columnsPerSecurityAlertReconciliationKeyRow = 5
	// RetiredSecurityAlertKeyBackfillMarkerName is the retired v1 marker name.
	RetiredSecurityAlertKeyBackfillMarkerName = "security_alert_reconciliation_keys_v1"
)

// SecurityAlertReconciliationFactKinds aliases the reader-owned kind surface
// in facts/active; the writer half below derives sidecar keys for exactly
// those kinds.
var SecurityAlertReconciliationFactKinds = activefacts.SecurityAlertReconciliationFactKinds

// IsSecurityAlertReconciliationFactKind reports whether factKind emits alert reconciliation keys.
func IsSecurityAlertReconciliationFactKind(factKind string) bool {
	for _, kind := range SecurityAlertReconciliationFactKinds {
		if factKind == kind {
			return true
		}
	}
	return false
}

// SecurityAlertReconciliationKeyRow is one row written to security_alert_reconciliation_keys.
type SecurityAlertReconciliationKeyRow struct {
	FactID       string
	ScopeID      string
	GenerationID string
	KeyKind      string
	KeyValue     string
}

// SecurityAlertReconciliationKeyRows derives one exploded row per legacy
// query predicate value, stored verbatim: no trim, no lowercase. The legacy
// arms compare exact values (payload->>'repository_id' = ANY($1),
// ?| on raw array elements), and cleanStringFilterValues trims only the
// filter side, so the sidecar must keep the fact's bytes untouched for the
// keyed reader to select exactly the legacy set. Scalar arms coerce JSON
// scalars the way ->> renders them (numbers and bools become their text
// form, the RelationshipReferencePayloadText contract, with floats
// formatted exponent-free as ->> renders them); only null, missing, and
// compound values yield nothing there.
func SecurityAlertReconciliationKeyRows(envelopes []facts.Envelope) []SecurityAlertReconciliationKeyRow {
	if len(envelopes) == 0 {
		return nil
	}

	rows := make([]SecurityAlertReconciliationKeyRow, 0, len(envelopes))
	appendKey := func(envelope facts.Envelope, kind, value string) {
		if value == "" {
			return
		}
		rows = append(rows, SecurityAlertReconciliationKeyRow{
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
		// RelationshipReferencePayloadText contract (->> parity), with an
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
		if envelope.IsTombstone || !IsSecurityAlertReconciliationFactKind(envelope.FactKind) {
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

// RefreshSecurityAlertReconciliationKeys replaces the batch's sidecar rows
// with the freshly derived keys in the same transaction that persists the
// facts. The delete covers every accepted fact id (including tombstones and
// retyped facts), so a fact that stops matching leaves no stale keys.
func RefreshSecurityAlertReconciliationKeys(
	ctx context.Context,
	database db.ExecQueryer,
	envelopes []facts.Envelope,
) error {
	if database == nil || len(envelopes) == 0 {
		return nil
	}

	factIDs := AcceptedFactIDs(envelopes)
	if len(factIDs) == 0 {
		return nil
	}
	if _, err := database.ExecContext(ctx, deleteSecurityAlertReconciliationKeysSQL, array.StringArray(factIDs)); err != nil {
		return fmt.Errorf("delete security alert reconciliation keys: %w", err)
	}

	rows := SecurityAlertReconciliationKeyRows(envelopes)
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
	rows []SecurityAlertReconciliationKeyRow,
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
			offset+1, offset+2, offset+3, offset+4, offset+5,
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

// SecurityAlertReconciliationUnconvergedQuery reports whether a cluster
// skipped the pre-retirement upgrade hop: the retired v1 marker is absent
// while at least one active fact whose payload derives at least one key
// row (the SecurityAlertReconciliationKeyRows contract) has none.
// Identifier-less facts derive zero rows by design and never flag.
// Completed databases short-circuit on the 1-row primary-key marker
// table: CASE only evaluates the census branch when the marker is
// absent (#12922).
const SecurityAlertReconciliationUnconvergedQuery = `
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

// RelationshipReferenceKeysUnconvergedQuery probes the migration 490
// partial index (WHERE keys_version < 3) in O(1) to detect any row that
// has not converged to keys_version >= 3 before the backfill loop retired.
const RelationshipReferenceKeysUnconvergedQuery = `
SELECT EXISTS (
    SELECT 1
    FROM relationship_reference_candidate_keys
    WHERE keys_version < 3
    LIMIT 1
)`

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
	alertUnconverged, err := scanSingleBoolQuery(ctx, queryer, SecurityAlertReconciliationUnconvergedQuery, RetiredSecurityAlertKeyBackfillMarkerName)
	if err != nil {
		return status, fmt.Errorf("check security alert reconciliation key convergence: %w", err)
	}
	relRefUnconverged, err := scanSingleBoolQuery(ctx, queryer, RelationshipReferenceKeysUnconvergedQuery)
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
