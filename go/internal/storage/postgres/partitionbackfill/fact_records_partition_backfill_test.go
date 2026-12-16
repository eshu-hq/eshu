// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package partitionbackfill

import (
	"strings"
	"testing"
)

// Fixtures below are byte-faithful pg_get_indexdef shapes captured from a
// full bootstrap (only the isolated schema qualifier varies); routing pins
// them so a predicate-shape regression fails here before it can
// under-index the shadow.
func TestRoutePartitionShadowIndex(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name             string
		indexName        string
		definition       string
		wantParent       bool
		wantFamilies     []string
		wantErrSubstring string
	}{
		{
			name:       "single family equality",
			indexName:  "fact_records_file_key_idx",
			definition: `CREATE INDEX fact_records_file_key_idx ON s.fact_records USING btree (scope_id, fact_id) WHERE ((fact_kind = 'file'::text) AND (is_tombstone = false))`,
			wantFamilies: []string{
				"code",
			},
		},
		{
			name:       "single family any array",
			indexName:  "fact_records_vulnerability_cve_active_scan_idx",
			definition: `CREATE INDEX fact_records_vulnerability_cve_active_scan_idx ON s.fact_records USING btree (observed_at, fact_id) WHERE ((fact_kind = ANY (ARRAY['vulnerability.cve'::text, 'vulnerability.known_exploited'::text])) AND (is_tombstone = false))`,
			wantFamilies: []string{
				"supply_chain",
			},
		},
		{
			name:       "trigram two families preserves fastupdate source",
			indexName:  "fact_records_anchor_payload_trgm_idx",
			definition: `CREATE INDEX fact_records_anchor_payload_trgm_idx ON s.fact_records USING gin (lower((payload)::text) gin_trgm_ops) WITH (fastupdate=off) WHERE (fact_kind = ANY (ARRAY['content'::text, 'file'::text, 'gcp_cloud_relationship'::text]))`,
			wantFamilies: []string{
				"code",
				"cloud_infra",
			},
		},
		{
			name:       "case fact_kind routes four families",
			indexName:  "fact_records_supply_chain_impact_foreign_key_guard_idx",
			definition: `CREATE INDEX fact_records_supply_chain_impact_foreign_key_guard_idx ON s.fact_records USING btree (fact_kind, scope_id, generation_id, fact_id) WHERE ((is_tombstone = false) AND (payload ?| CASE fact_kind WHEN 'vulnerability.cve'::text THEN ARRAY['package_id'::text] WHEN 'reducer_package_consumption_correlation'::text THEN ARRAY['purl'::text] WHEN 'oci_registry.image_manifest'::text THEN ARRAY['digest'::text] WHEN 'file'::text THEN ARRAY['path'::text] WHEN 'vulnerability.epss_score'::text THEN ARRAY['cve_id'::text] ELSE NULL::text[] END))`,
			wantFamilies: []string{
				"code",
				"kubernetes_runtime",
				"supply_chain",
				"reducer_derived",
			},
		},
		{
			name:       "identity epoch routes three families",
			indexName:  "fact_records_identity_epoch_idx_v2",
			definition: `CREATE INDEX fact_records_identity_epoch_idx_v2 ON s.fact_records USING btree (collector_kind, observed_at, fact_id) WHERE ((fact_kind = ANY (ARRAY['content_entity'::text, 'file'::text, 'aws_image_reference'::text, 'oci_registry.image_manifest'::text])) AND (is_tombstone = false))`,
			wantFamilies: []string{
				"code",
				"cloud_infra",
				"kubernetes_runtime",
			},
		},
		{
			name:       "consumption backfill routes two families across or",
			indexName:  "fact_records_package_manifest_consumption_backfill_idx",
			definition: `CREATE INDEX fact_records_package_manifest_consumption_backfill_idx ON s.fact_records USING btree (scope_id, fact_id) WHERE (((fact_kind = 'content_entity'::text) AND (source_system = 'git'::text)) OR (fact_kind = 'package_registry.package'::text))`,
			wantFamilies: []string{
				"code",
				"supply_chain",
			},
		},
		{
			name:       "ownership active routes supply chain and reducer",
			indexName:  "fact_records_package_ownership_active_idx",
			definition: `CREATE INDEX fact_records_package_ownership_active_idx ON s.fact_records USING btree (observed_at, fact_id) WHERE ((fact_kind = ANY (ARRAY['package_registry.package'::text, 'reducer_package_ownership_correlation'::text])) AND (is_tombstone = false))`,
			wantFamilies: []string{
				"supply_chain",
				"reducer_derived",
			},
		},
		{
			name:       "not like reducer routes seven leaves",
			indexName:  "fact_records_changed_since_live_keys_idx",
			definition: `CREATE INDEX fact_records_changed_since_live_keys_idx ON s.fact_records USING btree (scope_id, generation_id) WHERE ((is_tombstone = false) AND (fact_kind !~~ 'reducer\_%'::text))`,
			wantFamilies: []string{
				"code",
				"documentation",
				"cloud_infra",
				"identity_secrets",
				"kubernetes_runtime",
				"supply_chain",
				"operations",
			},
		},
		{
			name:       "global scope generation attaches to parent",
			indexName:  "fact_records_scope_generation_idx",
			definition: `CREATE INDEX fact_records_scope_generation_idx ON s.fact_records USING btree (scope_id, generation_id)`,
			wantParent: true,
		},
		{
			name:       "global collector status attaches to parent",
			indexName:  "fact_records_collector_status_active_idx",
			definition: `CREATE INDEX fact_records_collector_status_active_idx ON s.fact_records USING btree (collector_kind) WHERE (is_tombstone = false)`,
			wantParent: true,
		},
		{
			name:       "global keyset attaches to parent",
			indexName:  "fact_records_scope_generation_keyset_idx",
			definition: `CREATE INDEX fact_records_scope_generation_keyset_idx ON s.fact_records USING btree (scope_id, generation_id, observed_at, fact_id)`,
			wantParent: true,
		},
		{
			name:             "unique index fails closed",
			indexName:        "fact_records_some_unique_idx",
			definition:       `CREATE UNIQUE INDEX fact_records_some_unique_idx ON s.fact_records USING btree (stable_fact_key) WHERE ((fact_kind = 'file'::text) AND (is_tombstone = false))`,
			wantErrSubstring: "is unique",
		},
		{
			name:             "unmapped kind fails closed",
			indexName:        "fact_records_future_kind_idx",
			definition:       `CREATE INDEX fact_records_future_kind_idx ON s.fact_records USING btree (scope_id) WHERE ((fact_kind = 'future.not_a_kind'::text) AND (is_tombstone = false))`,
			wantErrSubstring: "unmapped fact_kind",
		},
		{
			name:             "unexpected kind-less index fails closed",
			indexName:        "fact_records_mystery_idx",
			definition:       `CREATE INDEX fact_records_mystery_idx ON s.fact_records USING btree (observed_at) WHERE (is_tombstone = false)`,
			wantErrSubstring: "not a known global",
		},
		{
			name:             "fact kind inequality fails closed",
			indexName:        "fact_records_negated_idx",
			definition:       `CREATE INDEX fact_records_negated_idx ON s.fact_records USING btree (scope_id) WHERE ((fact_kind <> 'file'::text) AND (is_tombstone = false))`,
			wantErrSubstring: "unsupported fact_kind negation",
		},
		{
			name:             "not like mixed with positive literal fails closed",
			indexName:        "fact_records_mixed_idx",
			definition:       `CREATE INDEX fact_records_mixed_idx ON s.fact_records USING btree (scope_id) WHERE ((fact_kind = 'file'::text) AND (fact_kind !~~ 'reducer\_%'::text))`,
			wantErrSubstring: "mixes NOT LIKE",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			route, err := routePartitionShadowIndex(tc.indexName, tc.definition)
			if tc.wantErrSubstring != "" {
				if err == nil {
					t.Fatalf("routePartitionShadowIndex(%q) = %+v, want error containing %q", tc.indexName, route, tc.wantErrSubstring)
				}
				if !strings.Contains(err.Error(), tc.wantErrSubstring) {
					t.Fatalf("routePartitionShadowIndex(%q) error = %q, want substring %q", tc.indexName, err.Error(), tc.wantErrSubstring)
				}
				return
			}
			if err != nil {
				t.Fatalf("routePartitionShadowIndex(%q) error = %v", tc.indexName, err)
			}
			if route.parentAttached != tc.wantParent {
				t.Fatalf("routePartitionShadowIndex(%q).parentAttached = %v, want %v", tc.indexName, route.parentAttached, tc.wantParent)
			}
			if tc.wantParent {
				return
			}
			if strings.Join(route.families, ",") != strings.Join(tc.wantFamilies, ",") {
				t.Fatalf("routePartitionShadowIndex(%q).families = %v, want %v", tc.indexName, route.families, tc.wantFamilies)
			}
		})
	}
}

func TestCollectPartitionKindLiteralsIgnoresPayloadKeys(t *testing.T) {
	t.Parallel()

	where := `(is_tombstone = false) AND (payload ?| CASE fact_kind WHEN 'file'::text THEN ARRAY['path'::text, 'digest'::text] WHEN 'vulnerability.cve'::text THEN ARRAY['package_id'::text] ELSE NULL::text[] END)`
	got := collectPartitionKindLiterals(where)
	want := []string{"file", "vulnerability.cve"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("collectPartitionKindLiterals = %v, want %v", got, want)
	}
}

func TestShadowPartitionIndexName(t *testing.T) {
	t.Parallel()

	single := partitionIndexRoute{families: []string{"code"}}
	multi := partitionIndexRoute{families: []string{"cloud_infra", "code"}}
	parent := partitionIndexRoute{parentAttached: true}

	if got := shadowPartitionIndexName("fact_records_file_key_idx", single, "code", false); got != "fact_records_file_key_idx" {
		t.Fatalf("stage single-family name = %q, want canonical", got)
	}
	if got := shadowPartitionIndexName("fact_records_anchor_payload_trgm_idx", multi, "code", false); got != "fact_records_anchor_payload_trgm_idx_code" {
		t.Fatalf("stage multi-family name = %q, want <idx>_<family>", got)
	}
	if got := shadowPartitionIndexName("fact_records_scope_generation_idx", parent, "", false); got != "fact_records_scope_generation_idx" {
		t.Fatalf("stage parent-attached name = %q, want canonical", got)
	}
	if got := shadowPartitionIndexName("fact_records_file_key_idx", single, "code", true); got != "sh_fact_records_file_key_idx" {
		t.Fatalf("isolated single-family name = %q, want sh_ prefix", got)
	}
	if got := shadowPartitionIndexName("fact_records_anchor_payload_trgm_idx", multi, "cloud_infra", true); got != "sh_fact_records_anchor_payload_trgm_idx_cloud_infra" {
		t.Fatalf("isolated multi-family name = %q, want sh_ prefix", got)
	}

	long := "fact_records_supply_chain_impact_foreign_key_guard_idx"
	truncated := shadowPartitionIndexName(long, partitionIndexRoute{families: []string{"code", "kubernetes_runtime", "reducer_derived", "supply_chain"}}, "kubernetes_runtime", false)
	if len(truncated) != 63 {
		t.Fatalf("truncated multi-family name %q has length %d, want 63", truncated, len(truncated))
	}
	seen := map[string]string{}
	for _, family := range []string{"code", "kubernetes_runtime", "reducer_derived", "supply_chain"} {
		name := shadowPartitionIndexName(long, partitionIndexRoute{families: []string{"code", "kubernetes_runtime", "reducer_derived", "supply_chain"}}, family, false)
		if prev, dup := seen[name]; dup {
			t.Fatalf("truncated names collide: %q for families %q and %q", name, prev, family)
		}
		seen[name] = family
	}
}

func TestTruncatePostgresIdentifier(t *testing.T) {
	t.Parallel()

	if got := truncatePostgresIdentifier("short"); got != "short" {
		t.Fatalf("truncatePostgresIdentifier(short) = %q", got)
	}
	exact := strings.Repeat("a", 63)
	if got := truncatePostgresIdentifier(exact); got != exact {
		t.Fatalf("truncatePostgresIdentifier(63) cut a 63-byte name")
	}
	long := strings.Repeat("b", 80)
	if got := truncatePostgresIdentifier(long); got != strings.Repeat("b", 63) {
		t.Fatalf("truncatePostgresIdentifier(80) = %d bytes, want 63", len(got))
	}
}

func TestRenderPartitionIndexBuild(t *testing.T) {
	t.Parallel()

	def := `CREATE INDEX fact_records_anchor_payload_trgm_idx ON s.fact_records USING gin (lower((payload)::text) gin_trgm_ops) WITH (fastupdate=off) WHERE (fact_kind = ANY (ARRAY['content'::text, 'file'::text]))`
	got, err := renderPartitionIndexBuild(def, "fact_records_anchor_payload_trgm_idx_code", `"eshu_partition_stage"."fact_records_code"`, "fastupdate=off")
	if err != nil {
		t.Fatalf("renderPartitionIndexBuild error = %v", err)
	}
	if strings.Count(got, "WITH (fastupdate=off)") != 1 {
		t.Fatalf("rendered build %q must carry WITH (fastupdate=off) exactly once", got)
	}
	if !strings.HasPrefix(got, `CREATE INDEX IF NOT EXISTS "fact_records_anchor_payload_trgm_idx_code" ON "eshu_partition_stage"."fact_records_code" USING gin `) {
		t.Fatalf("rendered build %q has wrong head", got)
	}
	if !strings.Contains(got, `WHERE (fact_kind = ANY (ARRAY['content'::text, 'file'::text]))`) {
		t.Fatalf("rendered build %q lost its predicate", got)
	}

	plain := `CREATE INDEX fact_records_file_key_idx ON s.fact_records USING btree (scope_id, fact_id) WHERE ((fact_kind = 'file'::text) AND (is_tombstone = false))`
	got, err = renderPartitionIndexBuild(plain, "fact_records_file_key_idx", `"eshu_partition_stage"."fact_records_code"`, "")
	if err != nil {
		t.Fatalf("renderPartitionIndexBuild error = %v", err)
	}
	if strings.Contains(got, "WITH (") {
		t.Fatalf("rendered build %q must not gain a WITH clause", got)
	}

	if _, err := renderPartitionIndexBuild("not an index definition", "x", "t", ""); err == nil {
		t.Fatal("renderPartitionIndexBuild(garbage) = nil error, want unparseable")
	}
}

func TestSplitPartitionIndexWhere(t *testing.T) {
	t.Parallel()

	head, where := splitPartitionIndexWhere(`USING btree (scope_id) WHERE ((fact_kind = 'file'::text))`)
	if head != "USING btree (scope_id)" || where != "((fact_kind = 'file'::text))" {
		t.Fatalf("split = (%q, %q)", head, where)
	}
	head, where = splitPartitionIndexWhere(`USING gin (lower((payload)::text) gin_trgm_ops)`)
	if where != "" || !strings.Contains(head, "USING gin") {
		t.Fatalf("split without WHERE = (%q, %q)", head, where)
	}
	head, where = splitPartitionIndexWhere(`USING btree (((payload ->> 'note'::text)) WHERE 'where'::text) WHERE ((fact_kind = 'file'::text))`)
	if where != "((fact_kind = 'file'::text))" {
		t.Fatalf("split with quoted where = (%q, %q), want predicate cut at top-level WHERE", head, where)
	}
}

func TestPlanPartitionIndexBuildsRejectsTruncatedNameCollision(t *testing.T) {
	t.Parallel()

	// Two distinct live index names sharing a 61-byte prefix collide once
	// the isolated sh_ prefix pushes them past PostgreSQL's 63-byte
	// identifier cap. Planning must fail closed naming both, never emit
	// two builds for one truncated name (Wave 25B P2 #9).
	shared := strings.Repeat("a", 61)
	indexes := []partitionShadowLiveIndex{
		{name: shared + "1", definition: "CREATE INDEX x ON t USING btree (scope_id)", route: partitionIndexRoute{families: []string{"code"}}},
		{name: shared + "2", definition: "CREATE INDEX y ON t USING btree (scope_id)", route: partitionIndexRoute{families: []string{"code"}}},
	}
	target := partitionShadowTarget{liveSchema: "s", shadowSchema: "s", parent: "p", leafPrefix: "p_", isolated: true}
	if _, err := planPartitionIndexBuilds(target, indexes); err == nil {
		t.Fatal("planPartitionIndexBuilds(colliding truncated names) = nil error, want a collision failure")
	} else if !strings.Contains(err.Error(), "collide") {
		t.Fatalf("planPartitionIndexBuilds(colliding truncated names) error = %q, want it to name the collision", err.Error())
	}
}

func TestPartitionInt64ArrayLiteral(t *testing.T) {
	t.Parallel()

	if got := partitionInt64ArrayLiteral([]int64{1, 42, 999}); got != "{1,42,999}" {
		t.Fatalf("partitionInt64ArrayLiteral([1 42 999]) = %q, want {1,42,999}", got)
	}
	if got := partitionInt64ArrayLiteral([]int64{7}); got != "{7}" {
		t.Fatalf("partitionInt64ArrayLiteral([7]) = %q, want {7}", got)
	}
}

func TestPartitionChunkSnapshotSQLIsSingleStatement(t *testing.T) {
	t.Parallel()

	sql := partitionChunkSnapshotSQL(`"s"."fact_records_partition_shadow"`)
	if strings.Contains(sql, ";") {
		t.Fatalf("partitionChunkSnapshotSQL contains a semicolon, want one statement:\n%s", sql)
	}
	for _, want := range []string{
		"WITH chunk_deltas AS",
		"FROM fact_records_partition_delta",
		"live_sum AS",
		"FROM fact_records WHERE",
		"shadow_sum AS",
		`FROM "s"."fact_records_partition_shadow" WHERE`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("partitionChunkSnapshotSQL lacks %q:\n%s", want, sql)
		}
	}
}

func TestPartitionFKLockTimeoutSQL(t *testing.T) {
	t.Parallel()

	if partitionFKLockTimeoutSQL != `SET LOCAL lock_timeout = '5s'` {
		t.Fatalf("partitionFKLockTimeoutSQL = %q, want SET LOCAL lock_timeout = '5s'", partitionFKLockTimeoutSQL)
	}
}

func TestConfigDefaults(t *testing.T) {
	t.Parallel()

	cfg := Config{}.withDefaults()
	if cfg.BatchSize != DefaultBatchSize {
		t.Fatalf("BatchSize = %d", cfg.BatchSize)
	}
	if cfg.MaxBatches != DefaultMaxBatches {
		t.Fatalf("MaxBatches = %d", cfg.MaxBatches)
	}
	if cfg.DeltaBatchSize != DefaultDeltaBatchSize {
		t.Fatalf("DeltaBatchSize = %d", cfg.DeltaBatchSize)
	}
	if cfg.Logger == nil {
		t.Fatal("Logger is nil")
	}
}
