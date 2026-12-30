// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const upsertBatchSize = 500

// Store persists materialized DNS records into dns_records_current and loads
// active sibling cloud resources for cross-scope join resolution.
type Store struct {
	DB db.ExecQueryer
}

// NewStore builds a Store over database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{DB: database}
}

// ReplaceGenerationRecords atomically upserts all materialized DNS records for
// (scopeID, generationID) and deletes any stale rows previously stored under
// the same (scopeID, generationID). When backed by a transactional database,
// it serializes writers per scope, skips late retries of superseded
// generations, and prunes superseded generations once the active generation
// writes so stale rows do not accumulate in dns_records_current.
func (s *Store) ReplaceGenerationRecords(
	ctx context.Context,
	scopeID string,
	generationID string,
	records []Record,
) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("clouddns: store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return fmt.Errorf("clouddns: scope_id and generation_id are required")
	}
	ordered, uids, err := normalizeWriteBatch(scopeID, generationID, records)
	if err != nil {
		return err
	}

	txCtx := db.WithQuerySummary(ctx, "clouddns.replace_generation_records")
	exec := s.DB
	var tx db.Transaction
	var activeGen string
	if beginner, ok := s.DB.(db.Beginner); ok {
		tx, err = beginner.Begin(txCtx)
		if err != nil {
			return fmt.Errorf("begin dns_records_current transaction: %w", err)
		}
		defer func() {
			if tx != nil {
				_ = tx.Rollback()
			}
		}()
		exec = tx
		if _, err := exec.ExecContext(txCtx, lockScopeSQL, scopeID); err != nil {
			return fmt.Errorf("lock dns_records_current scope: %w", err)
		}
		activeGen, err = activeScopeGeneration(txCtx, tx, scopeID)
		if err != nil {
			return err
		}
		if activeGen != "" && activeGen != generationID {
			return nil
		}
	}

	if len(ordered) == 0 {
		if _, err := exec.ExecContext(txCtx, deleteAllGenerationRecordsSQL, scopeID, generationID); err != nil {
			return fmt.Errorf("clear empty dns_records_current generation: %w", err)
		}
	} else {
		if _, err := exec.ExecContext(txCtx, deleteStaleGenerationRecordsSQL, scopeID, generationID, array.StringArray(uids)); err != nil {
			return fmt.Errorf("retract stale dns_records_current rows: %w", err)
		}
		for start := 0; start < len(ordered); start += upsertBatchSize {
			end := start + upsertBatchSize
			if end > len(ordered) {
				end = len(ordered)
			}
			if err := execUpsertBatch(txCtx, exec, ordered[start:end]); err != nil {
				return err
			}
		}
	}

	if tx != nil && activeGen == generationID {
		if _, err := exec.ExecContext(txCtx, deleteSupersededGenerationRecordsSQL, scopeID, generationID); err != nil {
			return fmt.Errorf("prune superseded dns_records_current generations: %w", err)
		}
	}

	if tx != nil {
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit dns_records_current transaction: %w", err)
		}
		tx = nil
	}
	return nil
}

func activeScopeGeneration(ctx context.Context, q db.Queryer, scopeID string) (string, error) {
	rows, err := q.QueryContext(ctx, activeScopeGenerationSQL, scopeID)
	if err != nil {
		return "", fmt.Errorf("read dns_records_current scope active generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("iterate dns_records_current scope active generation: %w", err)
		}
		return "", nil
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return "", fmt.Errorf("scan dns_records_current scope active generation: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate dns_records_current scope active generation: %w", err)
	}
	if !active.Valid {
		return "", nil
	}
	return strings.TrimSpace(active.String), nil
}

func normalizeWriteBatch(scopeID, generationID string, records []Record) ([]Record, []string, error) {
	if len(records) == 0 {
		return nil, nil, nil
	}
	dedup := make(map[string]Record, len(records))
	for _, rec := range records {
		uid := strings.TrimSpace(rec.RecordUID)
		if uid == "" {
			return nil, nil, fmt.Errorf("clouddns: record_uid is required")
		}
		provider := strings.ToLower(strings.TrimSpace(rec.Provider))
		if !IsValidProvider(provider) {
			return nil, nil, fmt.Errorf("clouddns: unsupported provider %q for record %q", rec.Provider, uid)
		}
		normalized := rec
		normalized.RecordUID = uid
		normalized.Provider = provider
		normalized.ScopeID = scopeID
		normalized.GenerationID = generationID
		normalized.AccountID = strings.TrimSpace(rec.AccountID)
		if provider == "azure" {
			normalized.AccountID = strings.ToLower(normalized.AccountID)
		}
		normalized.RecordType = strings.ToUpper(strings.TrimSpace(rec.RecordType))
		normalized.NormalizedRecordName = strings.TrimSpace(rec.NormalizedRecordName)
		if normalized.NormalizedRecordName == "" && !rec.IsFingerprinted {
			normalized.NormalizedRecordName = NormalizeDNSName(rec.RecordName)
		}
		if normalized.IsFingerprinted {
			if normalized.Targets == nil {
				normalized.Targets = []string{}
			}
		} else {
			normalized.Targets = NormalizeUnfingerprintedTargets(normalized.RecordType, normalized.Targets)
		}
		if normalized.UpdatedAt.IsZero() {
			normalized.UpdatedAt = time.Now().UTC()
		}
		dedup[uid] = normalized
	}
	uids := make([]string, 0, len(dedup))
	for uid := range dedup {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	ordered := make([]Record, 0, len(uids))
	for _, uid := range uids {
		ordered = append(ordered, dedup[uid])
	}
	return ordered, uids, nil
}

func execUpsertBatch(ctx context.Context, exec db.ExecQueryer, batch []Record) error {
	n := len(batch)
	uids := make(array.StringArray, n)
	providers := make(array.StringArray, n)
	scopes := make(array.StringArray, n)
	gens := make(array.StringArray, n)
	accounts := make(array.StringArray, n)
	regions := make(array.StringArray, n)
	zoneIDs := make(array.StringArray, n)
	zoneNames := make(array.StringArray, n)
	recNames := make(array.StringArray, n)
	normNames := make(array.StringArray, n)
	recTypes := make(array.StringArray, n)
	ttlStrings := make(array.StringArray, n)
	targetsJSON := make(array.StringArray, n)
	aliasNames := make(array.StringArray, n)
	aliasZoneIDs := make(array.StringArray, n)
	targetUIDs := make(array.StringArray, n)
	zoneUIDs := make(array.StringArray, n)
	fingerprinted := make([]bool, n)
	repoIDs := make(array.StringArray, n)
	updatedAt := make([]time.Time, n)

	for i, r := range batch {
		uids[i] = r.RecordUID
		providers[i] = r.Provider
		scopes[i] = r.ScopeID
		gens[i] = r.GenerationID
		accounts[i] = r.AccountID
		regions[i] = r.Region
		zoneIDs[i] = r.HostedZoneID
		zoneNames[i] = r.HostedZoneName
		recNames[i] = r.RecordName
		normNames[i] = r.NormalizedRecordName
		recTypes[i] = r.RecordType
		if r.TTL != nil {
			ttlStrings[i] = strconv.FormatInt(*r.TTL, 10)
		}
		encodedTargets, err := json.Marshal(r.Targets)
		if err != nil {
			return fmt.Errorf("marshal dns record targets for %s: %w", r.RecordUID, err)
		}
		targetsJSON[i] = string(encodedTargets)
		aliasNames[i] = r.AliasTargetDNSName
		aliasZoneIDs[i] = r.AliasTargetHostedZoneID
		targetUIDs[i] = r.TargetCloudResourceUID
		zoneUIDs[i] = r.ZoneCloudResourceUID
		fingerprinted[i] = r.IsFingerprinted
		repoIDs[i] = r.OwningRepoID
		updatedAt[i] = r.UpdatedAt.UTC()
	}

	if _, err := exec.ExecContext(
		ctx,
		upsertBatchSQL,
		uids,
		providers,
		scopes,
		gens,
		accounts,
		regions,
		zoneIDs,
		zoneNames,
		recNames,
		normNames,
		recTypes,
		ttlStrings,
		targetsJSON,
		aliasNames,
		aliasZoneIDs,
		targetUIDs,
		zoneUIDs,
		arrayBoolArg(fingerprinted),
		repoIDs,
		arrayTimeArg(updatedAt),
	); err != nil {
		return fmt.Errorf("upsert dns_records_current batch (%d rows): %w", n, err)
	}
	return nil
}

func arrayBoolArg(values []bool) array.StringArray {
	out := make(array.StringArray, len(values))
	for i, v := range values {
		if v {
			out[i] = "true"
		} else {
			out[i] = "false"
		}
	}
	return out
}

func arrayTimeArg(values []time.Time) array.StringArray {
	out := make(array.StringArray, len(values))
	for i, v := range values {
		out[i] = v.UTC().Format(time.RFC3339Nano)
	}
	return out
}

const lockScopeSQL = `SELECT pg_advisory_xact_lock(hashtextextended('dns_records_current|' || $1, 0))`

const activeScopeGenerationSQL = `
SELECT active_generation_id
FROM ingestion_scopes
WHERE scope_id = $1`

const deleteAllGenerationRecordsSQL = `
DELETE FROM dns_records_current
WHERE scope_id = $1
  AND generation_id = $2`

const deleteStaleGenerationRecordsSQL = `
DELETE FROM dns_records_current
WHERE scope_id = $1
  AND generation_id = $2
  AND NOT (record_uid = ANY($3::text[]))`

const deleteSupersededGenerationRecordsSQL = `
DELETE FROM dns_records_current
WHERE scope_id = $1
  AND generation_id <> $2`

const upsertBatchSQL = `
WITH input AS (
    SELECT *
    FROM UNNEST(
        $1::text[],
        $2::text[],
        $3::text[],
        $4::text[],
        $5::text[],
        $6::text[],
        $7::text[],
        $8::text[],
        $9::text[],
        $10::text[],
        $11::text[],
        $12::text[],
        $13::text[],
        $14::text[],
        $15::text[],
        $16::text[],
        $17::text[],
        $18::text[],
        $19::text[],
        $20::text[]
    ) AS u(
        record_uid,
        provider,
        scope_id,
        generation_id,
        account_id,
        region,
        hosted_zone_id,
        hosted_zone_name,
        record_name,
        normalized_record_name,
        record_type,
        ttl_raw,
        targets_json,
        alias_target_dns_name,
        alias_target_hosted_zone_id,
        target_cloud_resource_uid,
        zone_cloud_resource_uid,
        is_fingerprinted_raw,
        owning_repo_id,
        updated_at_raw
    )
)
INSERT INTO dns_records_current (
    record_uid,
    provider,
    scope_id,
    generation_id,
    account_id,
    region,
    hosted_zone_id,
    hosted_zone_name,
    record_name,
    normalized_record_name,
    record_type,
    ttl,
    targets,
    alias_target_dns_name,
    alias_target_hosted_zone_id,
    target_cloud_resource_uid,
    zone_cloud_resource_uid,
    is_fingerprinted,
    owning_repo_id,
    updated_at
)
SELECT
    i.record_uid,
    i.provider,
    i.scope_id,
    i.generation_id,
    i.account_id,
    i.region,
    i.hosted_zone_id,
    i.hosted_zone_name,
    i.record_name,
    i.normalized_record_name,
    i.record_type,
    NULLIF(i.ttl_raw, '')::bigint,
    COALESCE(ARRAY(SELECT jsonb_array_elements_text(i.targets_json::jsonb)), '{}'::text[]),
    i.alias_target_dns_name,
    i.alias_target_hosted_zone_id,
    i.target_cloud_resource_uid,
    i.zone_cloud_resource_uid,
    (i.is_fingerprinted_raw = 'true'),
    i.owning_repo_id,
    i.updated_at_raw::timestamptz
FROM input AS i
ON CONFLICT (scope_id, generation_id, record_uid) DO UPDATE SET
    provider = EXCLUDED.provider,
    account_id = EXCLUDED.account_id,
    region = EXCLUDED.region,
    hosted_zone_id = EXCLUDED.hosted_zone_id,
    hosted_zone_name = EXCLUDED.hosted_zone_name,
    record_name = EXCLUDED.record_name,
    normalized_record_name = EXCLUDED.normalized_record_name,
    record_type = EXCLUDED.record_type,
    ttl = EXCLUDED.ttl,
    targets = EXCLUDED.targets,
    alias_target_dns_name = EXCLUDED.alias_target_dns_name,
    alias_target_hosted_zone_id = EXCLUDED.alias_target_hosted_zone_id,
    target_cloud_resource_uid = EXCLUDED.target_cloud_resource_uid,
    zone_cloud_resource_uid = EXCLUDED.zone_cloud_resource_uid,
    is_fingerprinted = EXCLUDED.is_fingerprinted,
    owning_repo_id = EXCLUDED.owning_repo_id,
    updated_at = EXCLUDED.updated_at`
