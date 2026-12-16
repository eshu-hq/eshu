// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// partitionShadowFamilies is the exact fixed set of 8 LIST partition values
// migration 517 creates. There is no DEFAULT partition: every fact_kind maps
// to exactly one family via fact_domain_family (#11944).
var partitionShadowFamilies = []string{
	"code",
	"documentation",
	"cloud_infra",
	"identity_secrets",
	"kubernetes_runtime",
	"supply_chain",
	"operations",
	"reducer_derived",
}

// TestFactRecordsPartitionShadowMigrationShape pins migrations 517/517b
// (#11944 Stage 2B PR4a part 2): pure DDL that stages the shadow partitioned
// parent with exactly the 8 fixed LIST leaves plus the SECURITY DEFINER
// delta-capture function (517) and the guarded trigger that fires it
// (517b, split the way 516 split from 515: the lock-shape gate reads
// migration-time EXECUTE of DML text plus locking CREATE TRIGGER as
// lock-through-DML in one file). Both must never hold a lock through bulk
// DML (#7961), never duplicate a live secondary index name (the Go Phase 2
// builds those dynamically), and must exit as a no-op once fact_records is
// partitioned.
func TestFactRecordsPartitionShadowMigrationShape(t *testing.T) {
	t.Parallel()

	shadow := domainFamilyUniqueIdxDefinition(t, "fact_records_partition_shadow")
	trigger := domainFamilyUniqueIdxDefinition(t, "fact_records_partition_delta_trigger")
	code := sqlLineCommentPattern.ReplaceAllString(shadow.SQL, "")
	upper := strings.ToUpper(code)
	triggerCode := sqlLineCommentPattern.ReplaceAllString(trigger.SQL, "")
	triggerUpper := strings.ToUpper(triggerCode)

	// Shadow parent in both placement branches, partitioned by LIST.
	for _, want := range []string{
		"PARTITION BY LIST (DOMAIN_FAMILY)",
		"ESHU_PARTITION_STAGE.FACT_RECORDS",
		"FACT_RECORDS_PARTITION_SHADOW",
	} {
		if !strings.Contains(upper, want) {
			t.Fatalf("517 migration must contain %q", want)
		}
	}

	// Exactly the 8 fixed LIST leaves in each branch (16 FOR VALUES IN
	// total), each carrying 279's autovacuum reloptions (PG18 forbids
	// them on relkind = 'p' parents). No DEFAULT partition.
	if got := strings.Count(upper, "FOR VALUES IN"); got != 16 {
		t.Fatalf("517 migration has %d FOR VALUES IN clauses, want 16 (8 leaves x 2 branches)", got)
	}
	for _, family := range partitionShadowFamilies {
		bound := "FOR VALUES IN ('" + strings.ToUpper(family) + "')"
		if got := strings.Count(upper, bound); got != 2 {
			t.Fatalf("517 migration binds %q %d times, want 2 (stage + isolated branch)", bound, got)
		}
		for _, leaf := range []string{
			"FACT_RECORDS_" + strings.ToUpper(family),
			"FACT_RECORDS_PARTITION_SHADOW_" + strings.ToUpper(family),
		} {
			if !strings.Contains(upper, leaf) {
				t.Fatalf("517 migration must contain leaf partition %q", leaf)
			}
		}
	}
	if matched, _ := regexp.MatchString(`(?is)FOR VALUES[^;]*\bDEFAULT\b`, code); matched {
		t.Fatal("517 migration must not create a DEFAULT partition")
	}
	if got := strings.Count(code, "autovacuum_vacuum_scale_factor = 0.02"); got != 16 {
		t.Fatalf("517 migration sets autovacuum_vacuum_scale_factor = 0.02 %d times, want 16 (every leaf)", got)
	}
	if got := strings.Count(code, "autovacuum_vacuum_insert_scale_factor = 0.05"); got != 16 {
		t.Fatalf("517 migration sets autovacuum_vacuum_insert_scale_factor = 0.05 %d times, want 16 (every leaf)", got)
	}

	// Sole PRIMARY KEY (domain_family, fact_id) on each shadow parent: the
	// only unique index, so the #12897 dual-unique-index hazard cannot
	// recur. No outbound FKs, no secondary indexes here.
	if got := strings.Count(upper, "PRIMARY KEY (DOMAIN_FAMILY, FACT_ID)"); got != 2 {
		t.Fatalf("517 migration declares PRIMARY KEY (domain_family, fact_id) %d times, want 2 (one per branch)", got)
	}
	for _, want := range []string{
		"FACT_RECORDS_DOMAIN_FAMILY_MATCHES_KIND_CHK",
		"CHECK (DOMAIN_FAMILY = FACT_DOMAIN_FAMILY(FACT_KIND))",
	} {
		if !strings.Contains(upper, want) {
			t.Fatalf("517 migration must contain %q", want)
		}
	}
	for _, forbidden := range []string{"REFERENCES", "FOREIGN KEY", "CONCURRENTLY"} {
		if strings.Contains(upper, forbidden) {
			t.Fatalf("517 migration must not contain %q (outbound FKs and secondary indexes are built by the Go Phase 2)", forbidden)
		}
	}

	// Delta-capture function (517): SECURITY DEFINER, empty search_path,
	// the delta-table schema bound statically at migration time (EXECUTE
	// format ... current_schema()), and EXECUTE revoked from PUBLIC.
	for _, want := range []string{
		"SECURITY DEFINER",
		"SET SEARCH_PATH",
		"EXECUTE FORMAT",
		"CURRENT_SCHEMA()",
		"REVOKE ALL ON FUNCTION",
		"FACT_RECORDS_CAPTURE_PARTITION_DELTA",
		"FROM PUBLIC",
	} {
		if !strings.Contains(upper, want) {
			t.Fatalf("517 migration must contain %q", want)
		}
	}
	// Wave 25B P0 #1: zero runtime dynamic routing. TG_TABLE_SCHEMA must
	// be gone from both files (the installed body holds only static
	// schema-qualified INSERTs).
	for _, forbidden := range []string{"TG_TABLE_SCHEMA"} {
		if strings.Contains(upper, forbidden) || strings.Contains(triggerUpper, forbidden) {
			t.Fatalf("517/517b migrations must not contain %q (Wave 25B P0 #1: static schema binding)", forbidden)
		}
	}
	// Delta-capture trigger (517b): plain CREATE TRIGGER guarded by a
	// pg_trigger probe (Wave 25B P2 #12), so pre-cutover re-apply takes
	// zero lock instead of replacing the trigger.
	for _, want := range []string{
		"FACT_RECORDS_PARTITION_DELTA_CAPTURE_TRG",
		"CREATE TRIGGER",
		"AFTER INSERT OR UPDATE OR DELETE ON FACT_RECORDS",
		"FOR EACH ROW",
		"FROM PG_TRIGGER",
		"NOT TGISINTERNAL",
	} {
		if !strings.Contains(triggerUpper, want) {
			t.Fatalf("517b migration must contain %q", want)
		}
	}
	if strings.Contains(triggerUpper, "CREATE OR REPLACE TRIGGER") {
		t.Fatal("517b migration must not contain CREATE OR REPLACE TRIGGER (the pg_trigger guard replaces OR REPLACE)")
	}
	if got := strings.Count(code, "relkind"); got < 2 {
		t.Fatalf("517 migration references relkind %d times, want at least 2 (one post-cutover no-op guard per DO block)", got)
	}
	if got := strings.Count(triggerCode, "relkind"); got < 1 {
		t.Fatalf("517b migration references relkind %d times, want at least 1 (the post-cutover no-op guard)", got)
	}

	// Side tables with the exact backfill contract columns.
	for _, want := range []string{
		"FACT_RECORDS_PARTITION_BACKFILL_MARKERS",
		"FACT_RECORDS_PARTITION_BACKFILL_PROGRESS",
		"FACT_RECORDS_PARTITION_DELTA",
		"BIGSERIAL PRIMARY KEY",
		"CHECK (OP IN ('I', 'U', 'D'))",
	} {
		if !strings.Contains(upper, want) {
			t.Fatalf("517 migration must contain %q", want)
		}
	}

	// Pure DDL in both files: no statement-level UPDATE/DELETE/MERGE, no
	// INSERT ... SELECT, and no literal CREATE INDEX duplicating a live
	// secondary index name (shadow secondary indexes are built dynamically
	// in Go Phase 2, so TestIdentityEpochIndexIsCreatedOnceAndNeverDropped
	// and the replay guards stay green).
	dmlStatement := regexp.MustCompile(`(?im)^\s*(UPDATE|DELETE\s+FROM|MERGE)\b`)
	insertSelect := regexp.MustCompile(`(?is)\bINSERT\s+INTO\b[^;]*\bSELECT\b`)
	literalIndex := regexp.MustCompile(`(?is)\bCREATE\s+(?:UNIQUE\s+)?INDEX\b`)
	for _, file := range []struct {
		name string
		code string
	}{
		{"517", code},
		{"517b", triggerCode},
	} {
		if dmlStatement.MatchString(file.code) {
			t.Fatalf("%s migration must not contain statement-level UPDATE/DELETE/MERGE", file.name)
		}
		if insertSelect.MatchString(file.code) {
			t.Fatalf("%s migration must not contain INSERT ... SELECT", file.name)
		}
		if literalIndex.MatchString(file.code) {
			t.Fatalf("%s migration must not contain a literal CREATE INDEX (secondary indexes are built dynamically by the Go Phase 2)", file.name)
		}
	}
	if coordination.IsSoleConcurrentIndexStatement(shadow.SQL) {
		t.Fatal("IsSoleConcurrentIndexStatement(517) = true, want false: multi-statement DDL keeps the caller's lock_timeout")
	}
	if coordination.IsSoleConcurrentIndexStatement(trigger.SQL) {
		t.Fatal("IsSoleConcurrentIndexStatement(517b) = true, want false: the guarded trigger keeps the caller's lock_timeout")
	}
}
