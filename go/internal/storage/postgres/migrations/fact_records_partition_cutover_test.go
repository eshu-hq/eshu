// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// TestFactRecordsPartitionCutoverMigrationShape pins migration 524 (#11944
// Stage 2B PR4b): the atomic fact_records LIST-partition cutover. Pure DDL
// in one guarded idempotent DO block (zero statement-level DML, #7961):
// post-cutover no-op on relkind 'p', fail-closed 5s lock_timeout, the
// populated-DB ready-marker/zero-delta/FK/index pre-checks plus the
// post-lock delta re-check, the fresh-DB dynamic pg_get_indexdef clone
// (never a literal CREATE INDEX fact_records_ name, so the index-replay
// guards stay green and the fresh path matches partitionbackfill exactly),
// and the shared atomic swap (grants via aclexplode, non-internal trigger
// replay minus the delta capture trigger, security_invoker view rebind
// without a domain_family predicate, extended-statistics recreation, and
// the authorize_static_impact_public_v1 refresh).
func TestFactRecordsPartitionCutoverMigrationShape(t *testing.T) {
	t.Parallel()

	cutover := domainFamilyUniqueIdxDefinition(t, "fact_records_partition_cutover")
	if !strings.HasSuffix(cutover.Path, "/524_fact_records_partition_cutover.sql") {
		t.Fatalf("cutover path = %q, want suffix /524_fact_records_partition_cutover.sql", cutover.Path)
	}
	if stale := regexp.MustCompile(`\b52[23]\b`).FindString(cutover.SQL); stale != "" {
		t.Fatalf("524 migration still names stale migration number %q in operator text or diagnostics", stale)
	}
	code := sqlLineCommentPattern.ReplaceAllString(cutover.SQL, "")
	upper := strings.ToUpper(code)

	// Idempotent post-cutover no-op plus the fail-closed lock bound.
	for _, want := range []string{
		"RELKIND",
		"= 'P'",
		"RETURN",
		"LOCK_TIMEOUT",
		"'5S'",
	} {
		if !strings.Contains(upper, want) {
			t.Fatalf("524 migration must contain %q (idempotent no-op guard plus lock_timeout)", want)
		}
	}

	// Target resolution matching 517 in both placement branches.
	for _, want := range []string{
		"CURRENT_SCHEMA()",
		"ESHU_PARTITION_STAGE.FACT_RECORDS",
		"FACT_RECORDS_PARTITION_SHADOW",
	} {
		if !strings.Contains(upper, want) {
			t.Fatalf("524 migration must contain %q (517-matching shadow resolution)", want)
		}
	}

	// Populated-DB fail-closed pre-checks: ready marker, zero deltas, both
	// outbound FKs validated, live emptiness probe, and the post-lock
	// delta re-check.
	for _, want := range []string{
		"FACT_RECORDS_PARTITION_SHADOW_READY_V1",
		"FACT_RECORDS_PARTITION_DELTA",
		"FACT_RECORDS_SCOPE_ID_FKEY",
		"FACT_RECORDS_GENERATION_ID_FKEY",
		"CONVALIDATED",
		"ACCESS EXCLUSIVE",
		"RAISE EXCEPTION",
	} {
		if !strings.Contains(upper, want) {
			t.Fatalf("524 migration must contain %q (populated fail-closed pre-checks)", want)
		}
	}

	// Dynamic index clone from pg_get_indexdef with partitionbackfill's
	// routing inputs (WHERE-predicate fact_kind literals, the 7-leaf
	// reducer NOT LIKE rule, the known globals, reloptions, and 63-byte
	// truncation) -- never a literal CREATE INDEX fact_records_ name.
	for _, want := range []string{
		"PG_GET_INDEXDEF",
		"FACT_RECORDS_SCOPE_GENERATION_IDX",
		"FACT_RECORDS_COLLECTOR_STATUS_ACTIVE_IDX",
		"FACT_RECORDS_SCOPE_GENERATION_KEYSET_IDX",
		"RELOPTIONS",
		"63",
	} {
		if !strings.Contains(upper, want) {
			t.Fatalf("524 migration must contain %q (dynamic pg_get_indexdef clone)", want)
		}
	}
	if matched, _ := regexp.MatchString(`(?is)\bCREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?["']?FACT_RECORDS_`, code); matched {
		t.Fatal("524 migration must not contain a literal CREATE INDEX fact_records_ name (clone dynamically so the index-replay guards stay green)")
	}
	if strings.Contains(upper, "CONCURRENTLY") {
		t.Fatal("524 migration must not contain CONCURRENTLY (the cutover runs inside one ACCESS EXCLUSIVE transaction)")
	}

	// Shared atomic swap: grants via aclexplode (table plus column), the
	// delta-capture trigger drop, both swap spellings, view rebind with
	// security_invoker, extended statistics, and the 264 refresh.
	for _, want := range []string{
		"ACLEXPLODE",
		"RELACL",
		"ATTACL",
		"PG_GET_TRIGGERDEF",
		"FACT_RECORDS_PARTITION_DELTA_CAPTURE_TRG",
		"SET SCHEMA",
		"FACT_RECORDS_CUTOVER_OLD",
		"PG_GET_STATISTICSOBJDEF",
		"SECURITY_INVOKER",
		"CONTAINER_IMAGE_IDENTITY_CURRENT_SUPPORTS",
		"AUTHORIZE_STATIC_IMPACT_PUBLIC_V1",
		"PG_GET_FUNCTIONDEF",
	} {
		if !strings.Contains(upper, want) {
			t.Fatalf("524 migration must contain %q (atomic swap surface)", want)
		}
	}
	if matched, _ := regexp.MatchString(`(?i)\bDROP\s+(TABLE|SCHEMA|INDEX|TRIGGER|STATISTICS|VIEW)\b[^;]*\bCASCADE\b`, code); matched {
		t.Fatal("524 migration must not contain DROP ... CASCADE (the swap moves dependents by OID, never cascades)")
	}

	// The rebound view keeps the exact 478 definition: no domain_family
	// predicate yet (eshu-api reader roles lack SELECT (domain_family)
	// until PR4d after PR4-0b).
	viewRebind := regexp.MustCompile(`(?is)CREATE\s+OR\s+REPLACE\s+VIEW\s+\S*CONTAINER_IMAGE_IDENTITY_CURRENT_SUPPORTS.*?(;|\$[A-Za-z_]*\$)`)
	if loc := viewRebind.FindStringIndex(code); loc != nil {
		t.Fatalf("524 migration must rebind container_image_identity_current_supports from its captured pg_get_viewdef, not from a literal CREATE OR REPLACE VIEW: %q", code[loc[0]:loc[1]])
	}

	// Pure DDL: no statement-level UPDATE/DELETE/MERGE, no INSERT ...
	// SELECT, and no INSERT/UPDATE/DELETE literals at all (the lock-shape
	// gate reads EXECUTE text plus RAISE messages, so even diagnostics
	// must not name DML).
	dmlStatement := regexp.MustCompile(`(?im)^\s*(UPDATE|DELETE\s+FROM|MERGE)\b`)
	insertSelect := regexp.MustCompile(`(?is)\bINSERT\s+INTO\b[^;]*\bSELECT\b`)
	for _, file := range []struct {
		name string
		code string
	}{
		{"524", code},
	} {
		if dmlStatement.MatchString(file.code) {
			t.Fatalf("%s migration must not contain statement-level UPDATE/DELETE/MERGE", file.name)
		}
		if insertSelect.MatchString(file.code) {
			t.Fatalf("%s migration must not contain INSERT ... SELECT", file.name)
		}
	}
	if matched, _ := regexp.MatchString(`(?im)^\s*INSERT\b`, code); matched {
		t.Fatal("524 migration must not contain a statement-level INSERT (pure DDL only)")
	}
	// Gate mirror (#7961): migration_lock_shape.py refuses EXECUTE beside
	// any single-quoted literal naming UPDATE/DELETE/MERGE/COPY/INSERT
	// INTO (the static ON DELETE CASCADE foreign keys above are unquoted
	// statement text, which the gate's anchored patterns accept).
	literalPattern := regexp.MustCompile(`'(?:[^']|'')*'`)
	dmlInLiteral := regexp.MustCompile(`(?i)\b(UPDATE|DELETE|MERGE|COPY|INSERT\s+INTO)\b`)
	for _, lit := range literalPattern.FindAllString(code, -1) {
		if dmlInLiteral.MatchString(lit) {
			t.Fatalf("524 literal names DML, which the #7961 lock-shape gate refuses beside EXECUTE: %q", lit)
		}
	}
	if coordination.IsSoleConcurrentIndexStatement(cutover.SQL) {
		t.Fatal("IsSoleConcurrentIndexStatement(524) = true, want false: the cutover keeps the caller's lock_timeout")
	}
}
