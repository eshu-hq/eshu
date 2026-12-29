// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// skipPublicOnlyDefinitionsForIsolatedTestBootstrap drops public-only
// definitions when a test binary bootstraps a non-public schema, logging
// every skip loudly. Production binaries (testing.Testing() false),
// public-schema bootstraps, unresolvable executors, and schema-lookup
// failures all keep the full strict layout so 241's own guard still fires
// there. Callers needing authority tables must bootstrap public instead.
func skipPublicOnlyDefinitionsForIsolatedTestBootstrap(ctx context.Context, exec db.Executor, definitions []Definition, logger *slog.Logger) []Definition {
	if !testing.Testing() {
		return definitions
	}
	hasPublicOnly := false
	for _, def := range definitions {
		if def.PublicOnly {
			hasPublicOnly = true
			break
		}
	}
	if !hasPublicOnly {
		return definitions
	}
	schema, ok := bootstrapCurrentSchema(ctx, exec)
	if !ok || schema == "public" {
		return definitions
	}
	kept := make([]Definition, 0, len(definitions))
	for _, def := range definitions {
		if !def.PublicOnly {
			kept = append(kept, def)
			continue
		}
		logger.Warn("postgres bootstrap skips public-only migration for isolated test schema",
			"migration", def.Name, "schema", schema)
	}
	return kept
}

// bootstrapCurrentSchema reports the session's first search_path schema for
// query-capable executors. Unknown executor shapes report ok=false so the
// caller keeps the strict full layout.
func bootstrapCurrentSchema(ctx context.Context, exec db.Executor) (string, bool) {
	queryer, ok := bootstrapQueryer(exec)
	if !ok {
		return "", false
	}
	var schema string
	if err := queryer.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		return "", false
	}
	return schema, true
}

func bootstrapQueryer(exec db.Executor) (bootstrapSchemaQueryer, bool) {
	if sqldb, ok := exec.(SQLDB); ok {
		if sqldb.DB == nil {
			return nil, false
		}
		return sqldb.DB, true
	}
	queryer, ok := exec.(bootstrapSchemaQueryer)
	return queryer, ok
}

// bootstrapSchemaQueryer is the read half executors need for the isolated
// test-schema probe. *sql.DB, *sql.Conn, and *sql.Tx all satisfy it.
type bootstrapSchemaQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Wave 2A v1.0 squash (Option A): ledger-only adoption of the 001/002
// baselines on pre-squash databases. Adoption runs inside
// applyTrackedDefinitions under the advisory lock, after the ledger load
// and before plan construction, and only for definitions present in the
// (post-skip) list being applied -- an isolated schema that skips 002
// adopts 001 only. It never deletes or rewrites a pre-squash receipt; it
// only inserts the baseline receipt(s), idempotently, so a crash between
// the 001 and 002 inserts resumes cleanly on the next run. Legacy pins
// below are migrations.Checksum(...) values computed at base commit
// 5a383a71e4 (see scripts/generate-postgres-v1-baseline.sh provenance).
const (
	legacy557Path      = "go/internal/storage/postgres/migrations/557_crossplane_composition_targets.sql"
	legacy557Checksum  = "7f2ab5f33b935665aff6ff225ae71efad09a75a0a47dac409f3514f9660131e3"
	legacy555BPath     = "go/internal/storage/postgres/migrations/555b_scanner_worker_producer_v2.sql"
	legacy555BChecksum = "9dae0e2414d2b55a504884e698c9f0cee946da746c3b787c5c99039fb3802cbc"
	legacy559Path      = "go/internal/storage/postgres/migrations/559_drop_retired_webhook_trigger_tables.sql"
	legacy559Checksum  = "35bbf0be16e345996864a2931b8a3edfc1d3bfb182d01f4406564230edaeffa0"
	legacy004Path      = "go/internal/storage/postgres/migrations/004_content_store.sql"
	// legacy004DeferredAliasChecksum is the pre-#8028 deferred-004 checksum
	// checksum_alias.go accepted (retired with the squash; adoption still
	// recognizes databases that recorded it).
	legacy004DeferredAliasChecksum = "027b3563ab35a7824f5add728209998f530497a1ed3a7293844bd5e4ad53fdf4"
)

// legacyContentStoreDeferredChecksum is the shipped deferred-004 checksum
// (the contentStoreSchemaWithoutSearchIndexesSQL constant's digest).
var legacyContentStoreDeferredChecksum = migrationChecksum(contentStoreSchemaWithoutSearchIndexesSQL)

var fullBaseline001SQL = func() string {
	for _, def := range migrations.BootstrapDefinitions() {
		if def.Path == migrations.BaselinePath {
			return def.SQL
		}
	}
	return ""
}()

func (executor schemaConnectionExecutor) recordBaselineReceipt(ctx context.Context, ledger *schemaMigrationLedger, path, variant, checksum string) error {
	if _, err := executor.ExecContext(ctx,
		"INSERT INTO "+ledger.table+" (path, variant, checksum_sha256) VALUES ($1, $2, $3) ON CONFLICT (path, variant) DO NOTHING",
		path, variant, checksum,
	); err != nil {
		return fmt.Errorf("record baseline adoption %s (%s): %w", path, variant, err)
	}
	ledger.applied[schemaMigrationKey{path: path, variant: variant}] = checksum
	return nil
}

func (executor schemaConnectionExecutor) contentSubstringIndexesValid(ctx context.Context) (bool, error) {
	var valid bool
	err := executor.conn.QueryRowContext(ctx, `SELECT CASE WHEN to_regprocedure(format('%I.eshu_content_substring_indexes_valid()', current_schema())) IS NULL THEN FALSE ELSE eshu_content_substring_indexes_valid() END`).Scan(&valid)
	if err != nil {
		return false, fmt.Errorf("probe eshu_content_substring_indexes_valid(): %w", err)
	}
	return valid, nil
}

func (executor schemaConnectionExecutor) factRecordsCatalogProven(ctx context.Context) (partitioned, pk, notNull bool, err error) {
	err = executor.conn.QueryRowContext(ctx, `
SELECT
  EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
          WHERE n.nspname = current_schema() AND c.relname = 'fact_records' AND c.relkind = 'p'),
  EXISTS (SELECT 1 FROM (
            SELECT string_agg(a.attname, ',' ORDER BY k.ord) AS cols
            FROM pg_index i
            JOIN pg_class t ON t.oid = i.indrelid
            JOIN pg_namespace n ON n.oid = t.relnamespace
            JOIN LATERAL unnest(string_to_array(i.indkey::text, ' ')::int[]) WITH ORDINALITY AS k(attnum, ord) ON true
            JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum = k.attnum
            WHERE i.indisprimary AND n.nspname = current_schema() AND t.relname = 'fact_records'
          ) pk WHERE pk.cols = 'domain_family,fact_id'),
  EXISTS (SELECT 1 FROM pg_attribute a JOIN pg_class t ON t.oid = a.attrelid
          JOIN pg_namespace n ON n.oid = t.relnamespace
          WHERE n.nspname = current_schema() AND t.relname = 'fact_records'
            AND a.attname = 'domain_family' AND a.attnotnull)
`).Scan(&partitioned, &pk, &notNull)
	if err != nil {
		return false, false, false, fmt.Errorf("prove fact_records catalog shape for baseline adoption: %w", err)
	}
	return partitioned, pk, notNull, nil
}

func (executor schemaConnectionExecutor) invalidIndexNames(ctx context.Context) ([]string, error) {
	rows, err := executor.conn.QueryContext(ctx, `
SELECT c.relname::text FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema() AND NOT i.indisvalid ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("inspect invalid indexes for baseline adoption: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan invalid index for baseline adoption: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read invalid indexes for baseline adoption: %w", err)
	}
	return names, nil
}

// retiredWebhookTriggerTablesPresent lists any of the four tables
// pre-squash migration 559 dropped that still exist in the current
// schema. Adoption requires the 559 receipt AND their absence, so a
// database that stopped before 559 fails closed instead of adopting
// 001 over a catalog that still holds the retired tables (which the
// baseline never drops, permanently orphaning them).
func (executor schemaConnectionExecutor) retiredWebhookTriggerTablesPresent(ctx context.Context) ([]string, error) {
	rows, err := executor.conn.QueryContext(ctx, `
SELECT c.relname::text FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = current_schema()
  AND c.relkind IN ('r', 'p')
  AND c.relname IN ('aws_freshness_triggers', 'gcp_freshness_triggers', 'incident_freshness_triggers', 'cicd_actions_deliveries')
ORDER BY 1`)
	if err != nil {
		return nil, fmt.Errorf("inspect retired webhook trigger tables for baseline adoption: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan retired webhook trigger table for baseline adoption: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read retired webhook trigger tables for baseline adoption: %w", err)
	}
	return names, nil
}

func (executor schemaConnectionExecutor) rolePolicyStateExists(ctx context.Context) (bool, error) {
	var exists bool
	err := executor.conn.QueryRowContext(ctx, `SELECT to_regclass(format('%I.role_policy_state', 'eshu_security')) IS NOT NULL`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("probe eshu_security.role_policy_state: %w", err)
	}
	return exists, nil
}

// adoptOrPromoteBaselines performs the ledger-only v1 baseline adoption
// (and deferred-to-full promotion) described above. Every predicate must
// pass; any failure is a fail-closed error naming the predicate, never a
// partial DDL apply.
func (executor schemaConnectionExecutor) adoptOrPromoteBaselines(
	ctx context.Context,
	definitions []Definition,
	ledger *schemaMigrationLedger,
	logger *slog.Logger,
) error {
	defByPath := make(map[string]Definition, len(definitions))
	for _, def := range definitions {
		defByPath[def.Path] = def
	}
	def001, has001 := defByPath[migrations.BaselinePath]
	_, has002 := defByPath[migrations.BaselinePublicOnlyPath]
	if !has001 && !has002 {
		return nil
	}
	receipt := func(path, variant string) (string, bool) {
		v, ok := ledger.applied[schemaMigrationKey{path: path, variant: variant}]
		return v, ok
	}
	rec557, has557 := receipt(legacy557Path, "full")
	if has557 && rec557 != legacy557Checksum {
		return fmt.Errorf("v1 baseline adoption refused: legacy 557 receipt checksum %s does not match pin %s", rec557, legacy557Checksum)
	}
	rec555B, has555B := receipt(legacy555BPath, "full")
	if has555B && rec555B != legacy555BChecksum {
		return fmt.Errorf("v1 baseline adoption refused: legacy 555b receipt checksum %s does not match pin %s", rec555B, legacy555BChecksum)
	}
	rec559, has559 := receipt(legacy559Path, "full")
	if has559 && rec559 != legacy559Checksum {
		return fmt.Errorf("v1 baseline adoption refused: legacy 559 receipt checksum %s does not match pin %s", rec559, legacy559Checksum)
	}
	_, has001Full := receipt(migrations.BaselinePath, "full")
	rec001Deferred, has001Deferred := receipt(migrations.BaselinePath, "deferred")
	// A deferred checksum alias recorded for full-checksum comparisons by
	// the old tracker is not a baseline receipt; only exact variants count.
	baselinePresent := has001Full || has001Deferred
	if !has557 && !baselinePresent {
		if len(ledger.applied) == 0 {
			return nil // fresh database: normal apply path
		}
		return fmt.Errorf("v1 baseline adoption refused: schema ledger holds %d pre-squash receipts without the 557 pin or a v1 baseline receipt; finish the upgrade on the archive/pre-v1-migrations-598 build first", len(ledger.applied))
	}
	var adopted, predicates []string
	if has557 && !baselinePresent {
		partitioned, pk, notNull, err := executor.factRecordsCatalogProven(ctx)
		if err != nil {
			return err
		}
		if !partitioned || !pk || !notNull {
			return fmt.Errorf("v1 baseline adoption refused: fact_records catalog proof failed (partitioned=%v pk=(domain_family,fact_id)=%v domain_family_not_null=%v)", partitioned, pk, notNull)
		}
		invalid, err := executor.invalidIndexNames(ctx)
		if err != nil {
			return err
		}
		if len(invalid) > 0 {
			return fmt.Errorf("v1 baseline adoption refused: invalid indexes in schema %s: %s", ledger.schema, strings.Join(invalid, ","))
		}
		if !has559 {
			return fmt.Errorf("v1 baseline adoption refused: no legacy 559 full receipt (559_drop_retired_webhook_trigger_tables.sql); finish the upgrade on the archive/pre-v1-migrations-598 build first")
		}
		retiredPresent, err := executor.retiredWebhookTriggerTablesPresent(ctx)
		if err != nil {
			return err
		}
		if len(retiredPresent) > 0 {
			return fmt.Errorf("v1 baseline adoption refused: retired webhook trigger tables still present in schema %s: %s", ledger.schema, strings.Join(retiredPresent, ","))
		}
		predicates = append(predicates, "legacy_557_pin", "fact_records_partitioned_pk_notnull", "no_invalid_indexes", "legacy_559_pin", "retired_webhook_tables_absent")
		valid, err := executor.contentSubstringIndexesValid(ctx)
		if err != nil {
			return err
		}
		_, has004Full := receipt(legacy004Path, "full")
		rec004Deferred, has004Deferred := receipt(legacy004Path, "deferred")
		if has004Deferred && !has004Full &&
			rec004Deferred != legacyContentStoreDeferredChecksum && rec004Deferred != legacy004DeferredAliasChecksum {
			return fmt.Errorf("v1 baseline adoption refused: deferred 004 receipt checksum %s matches neither known deferred pin; refusing to adopt 001 as full", rec004Deferred)
		}
		deferred004 := has004Deferred && !has004Full &&
			(rec004Deferred == legacyContentStoreDeferredChecksum || rec004Deferred == legacy004DeferredAliasChecksum)
		variant, pin := "full", migrationChecksum(fullBaseline001SQL)
		if !valid && has001 && (deferred004 || migrationVariant(def001) == "deferred") {
			variant, pin = "deferred", migrationChecksum(migrations.DeferredBaselineSQL())
		}
		if err := executor.recordBaselineReceipt(ctx, ledger, migrations.BaselinePath, variant, pin); err != nil {
			return err
		}
		adopted = append(adopted, migrations.BaselinePath+" ("+variant+")")
		has001Full = variant == "full"
		has001Deferred = variant == "deferred"
		rec001Deferred = pin
	}
	if has002 {
		if _, ok := receipt(migrations.BaselinePublicOnlyPath, "full"); !ok && (has557 || has555B) {
			var failed []string
			if ledger.schema != "public" {
				failed = append(failed, "current_schema() != 'public'")
			}
			if !has555B {
				failed = append(failed, "missing legacy 555b full receipt")
			}
			exists, err := executor.rolePolicyStateExists(ctx)
			if err != nil {
				return err
			}
			if !exists {
				failed = append(failed, "eshu_security.role_policy_state missing")
			}
			if len(failed) > 0 {
				return fmt.Errorf("v1 baseline 002 adoption refused: %s", strings.Join(failed, "; "))
			}
			predicates = append(predicates, "public_schema", "legacy_555b_pin", "role_policy_state_present")
			pin := migrationChecksum(defByPath[migrations.BaselinePublicOnlyPath].SQL)
			if err := executor.recordBaselineReceipt(ctx, ledger, migrations.BaselinePublicOnlyPath, "full", pin); err != nil {
				return err
			}
			adopted = append(adopted, migrations.BaselinePublicOnlyPath+" (full)")
		}
	}
	if has001 && migrationVariant(def001) == "full" && has001Deferred && !has001Full {
		valid, err := executor.contentSubstringIndexesValid(ctx)
		if err != nil {
			return err
		}
		if valid {
			deferredPin := migrationChecksum(migrations.DeferredBaselineSQL())
			if rec001Deferred != deferredPin {
				return fmt.Errorf("v1 baseline promotion refused: deferred 001 receipt checksum %s does not match pin %s", rec001Deferred, deferredPin)
			}
			pin := migrationChecksum(fullBaseline001SQL)
			if err := executor.recordBaselineReceipt(ctx, ledger, migrations.BaselinePath, "full", pin); err != nil {
				return err
			}
			adopted = append(adopted, migrations.BaselinePath+" (promoted deferred->full, ledger-only)")
			predicates = append(predicates, "content_substring_indexes_valid")
		}
	}
	if len(adopted) > 0 {
		logger.InfoContext(ctx, "postgres v1 baseline adopted for pre-squash schema",
			telemetry.EventAttr("bootstrap.postgres.baseline_adopted"),
			"adopted", strings.Join(adopted, ", "),
			"predicates", strings.Join(predicates, ","),
		)
	}
	return nil
}
