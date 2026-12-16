// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

const (
	ssmHostAppNameLookupIndex  = "fact_records_aws_ssm_host_app_name_lookup_idx"
	ssmHostInstanceLookupIndex = "fact_records_aws_ssm_host_instance_lookup_idx"
	ssmHostInstanceIndex       = "fact_records_ssm_host_instance_idx"
	ssmHostNoiseScopesCount    = 40
	ssmHostNoiseRowsPerScope   = 250
	ssmHostRetainedGenerations = 30
)

func openSSMHostProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_SSM_HOST_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_SSM_HOST_STORE_PROOF_DISPOSABLE"))
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("derive Postgres administrative DSN: %v", err)
		}
	}
	tmpl := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			for _, def := range migrations.BootstrapDefinitions() {
				if _, execErr := database.ExecContext(ctx, def.SQL); execErr != nil {
					return fmt.Errorf("apply %s (%s): %w", def.Name, def.Path, execErr)
				}
			}
			return nil
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, tmpl)
}

func seedSSMHostProofFixture(ctx context.Context, t *testing.T, database *sql.DB) {
	t.Helper()

	mustExec := func(label, stmt string, args ...any) {
		t.Helper()
		if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}

	const targetScope = "aws-ssm://111111111111/us-east-1"
	mustExec("insert target scope", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'aws_ssm', 'aws-ssm', $1, 'collector-aws-cloud', $1, now(), now(), 'active', '{}'::jsonb)`,
		targetScope)
	mustExec("insert target generations", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
VALUES ($1 || '/g1', $1, 'synthetic', now(), now(), 'active', now(), '{}'::jsonb),
       ($1 || '/g0', $1, 'synthetic', now(), now(), 'superseded', now(), '{}'::jsonb)`,
		targetScope)
	mustExec("activate target scope", `
UPDATE ingestion_scopes SET active_generation_id = $1 || '/g1' WHERE scope_id = $1`,
		targetScope)

	seedFact := func(id, scopeID, genID, factKind string, tombstone bool, payload string) {
		mustExec("insert "+id, `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, $4, fact_domain_family($4), $1, '1.0.0', 'aws-ssm', $1, now(), now(), $5, $6::jsonb)`,
			id, scopeID, genID, factKind, tombstone, payload)
	}

	seedFact("ssm-app-target-1", targetScope, targetScope+"/g1", cloud.SSMHostApplicationFactKind, false,
		`{"partition":"aws","account_id":"111111111111","region":"us-east-1","instance_id":"i-target-1","capture_time":"2026-12-07T00:00:00Z","name":"Apache-Tomcat","version":"9.0.31","package_id":"apache-tomcat"}`)
	seedFact("ssm-app-target-2", targetScope, targetScope+"/g1", cloud.SSMHostApplicationFactKind, false,
		`{"partition":"aws","account_id":"111111111111","region":"us-east-1","instance_id":"i-target-2","capture_time":"2026-12-07T00:00:00Z","name":"apache_tomcat-util","version":"9.0.31","package_id":"apache_tomcat-util"}`)
	seedFact("ssm-plat-target-1", targetScope, targetScope+"/g1", cloud.SSMHostPlatformFactKind, false,
		`{"partition":"aws","account_id":"111111111111","region":"us-east-1","instance_id":"i-target-1","source_type":"ssm_inventory","capture_time":"2026-12-07T00:00:00Z","observation_time":"2026-12-07T00:05:00Z","platform_type":"Linux","platform_name":"AmazonLinux","platform_version":"2"}`)
	seedFact("ssm-app-superseded", targetScope, targetScope+"/g0", cloud.SSMHostApplicationFactKind, false,
		`{"partition":"aws","account_id":"111111111111","region":"us-east-1","instance_id":"i-target-1","capture_time":"2026-12-07T00:00:00Z","name":"Apache-Tomcat","version":"8.5.0"}`)
	seedFact("ssm-app-tombstone", targetScope, targetScope+"/g1", cloud.SSMHostApplicationFactKind, true,
		`{"partition":"aws","account_id":"111111111111","region":"us-east-1","instance_id":"i-target-1","capture_time":"2026-12-07T00:00:00Z","name":"Apache-Tomcat","version":"9.0.0"}`)

	// Retained history at generation-retention depth, so the plans below see
	// candidates from many generations. i-target-silent reported in none of
	// the newer ones, which makes its resolution walk them.
	mustExec("seed retained generations", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
SELECT $1 || '/h' || n, $1, 'synthetic', now() - n * interval '1 hour', now() - n * interval '1 hour',
  'superseded', now() - n * interval '1 hour', '{}'::jsonb
FROM generate_series(1, $2::int) n`, targetScope, ssmHostRetainedGenerations)
	mustExec("seed retained facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'retained:' || host || ':' || n, $1, $1 || '/h' || n, 'aws_ssm_host_application',
  fact_domain_family('aws_ssm_host_application'),
  'retained:' || host || ':' || n, '1.0.0', 'aws-ssm', 'retained:' || host || ':' || n, now(), now(), false,
  jsonb_build_object('partition', 'aws', 'account_id', '111111111111', 'region', 'us-east-1',
    'instance_id', host, 'capture_time', '2026-12-06T00:00:00Z', 'name', 'retained-app', 'version', '1.0.0')
FROM generate_series(1, $2::int) n
CROSS JOIN unnest(ARRAY['i-target-1', 'i-target-silent']) AS host
WHERE host = 'i-target-1' OR n = $2::int`, targetScope, ssmHostRetainedGenerations)

	// Seed bulk noise across active scopes so planner statistics reflect
	// selective partial-index lookups on fact_records.
	mustExec("seed noise scopes", `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
  partition_key, observed_at, ingested_at, status, payload)
SELECT 'aws-ssm://noise-' || g, 'aws_ssm', 'aws-ssm', 'noise-' || g, 'collector-aws-cloud',
  'aws-ssm://noise-' || g, now(), now(), 'active', '{}'::jsonb
FROM generate_series(1, $1) g`, ssmHostNoiseScopesCount)
	mustExec("seed noise generations", `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
SELECT 'aws-ssm://noise-' || g || '/g1', 'aws-ssm://noise-' || g, 'synthetic', now(), now(), 'active', now(), '{}'::jsonb
FROM generate_series(1, $1) g`, ssmHostNoiseScopesCount)
	mustExec("activate noise scopes", `
UPDATE ingestion_scopes SET active_generation_id = scope_id || '/g1' WHERE scope_id LIKE 'aws-ssm://noise-%'`)
	mustExec("seed noise facts", `
INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key, schema_version,
  source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
SELECT 'noise:' || g || ':' || n,
  'aws-ssm://noise-' || g, 'aws-ssm://noise-' || g || '/g1',
  CASE
    WHEN n % 4 = 0 THEN 'aws_ssm_host_application'
    WHEN n % 4 = 1 THEN 'aws_ssm_host_platform'
    ELSE 'sbom.component'
  END,
  fact_domain_family(CASE
    WHEN n % 4 = 0 THEN 'aws_ssm_host_application'
    WHEN n % 4 = 1 THEN 'aws_ssm_host_platform'
    ELSE 'sbom.component'
  END),
  'noise:' || g || ':' || n, '1.0.0', 'synthetic', 'noise:' || n, now(), now(), false,
  CASE
    WHEN n % 4 = 0 THEN jsonb_build_object(
      'partition', 'aws', 'account_id', '999999999999', 'region', 'us-west-2',
      'instance_id', 'i-noise-' || g || '-' || n,
      'name', 'noise-app-' || ((g * 1000 + n)::text),
      'version', '1.0.0'
    )
    WHEN n % 4 = 1 THEN jsonb_build_object(
      'partition', 'aws', 'account_id', '999999999999', 'region', 'us-west-2',
      'instance_id', 'i-noise-' || g || '-' || n,
      'platform_name', 'AmazonLinux', 'platform_version', '2'
    )
    ELSE jsonb_build_object('document_id', 'doc-' || g, 'cpe', 'cpe:2.3:a:noise:pkg:1.0.0:*:*:*:*:*:*:*')
  END
FROM generate_series(1, $1) g CROSS JOIN generate_series(1, $2) n`,
		ssmHostNoiseScopesCount, ssmHostNoiseRowsPerScope)

	mustExec("vacuum analyze", `VACUUM ANALYZE fact_records, ingestion_scopes, scope_generations`)
}

func formatSQLLiteral(arg any) (string, error) {
	quote := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	switch v := arg.(type) {
	case string:
		return quote(v), nil
	case int:
		return fmt.Sprintf("%d", v), nil
	case array.StringArray:
		quoted := make([]string, len(v))
		for i, item := range v {
			quoted[i] = quote(item)
		}
		return "ARRAY[" + strings.Join(quoted, ", ") + "]::text[]", nil
	case []string:
		quoted := make([]string, len(v))
		for i, item := range v {
			quoted[i] = quote(item)
		}
		return "ARRAY[" + strings.Join(quoted, ", ") + "]::text[]", nil
	default:
		return "", fmt.Errorf("unsupported EXPLAIN arg type %T", arg)
	}
}

func explainPreparedPlan(ctx context.Context, t *testing.T, conn *sql.Conn, stmtName, planMode, query string, args []any) string {
	t.Helper()
	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode = %s: %v", planMode, err)
	}
	if _, err := conn.ExecContext(ctx, "PREPARE "+stmtName+" AS "+query); err != nil {
		t.Fatalf("PREPARE %s (%s): %v\nSQL:\n%s", stmtName, planMode, err, query)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "DEALLOCATE "+stmtName)
	}()

	litArgs := make([]string, len(args))
	for i, arg := range args {
		lit, err := formatSQLLiteral(arg)
		if err != nil {
			t.Fatalf("format arg[%d]: %v", i, err)
		}
		litArgs[i] = lit
	}
	execSQL := fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s(%s)", stmtName, strings.Join(litArgs, ", "))
	rows, err := conn.QueryContext(ctx, execSQL)
	if err != nil {
		t.Fatalf("EXPLAIN (%s / %s): %v\n%s", stmtName, planMode, err, execSQL)
	}
	defer func() { _ = rows.Close() }()

	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN row: %v", err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN rows: %v", err)
	}
	return strings.Join(lines, "\n")
}

type sqlQueryer struct {
	*sql.DB
}

func (q sqlQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return q.DB.QueryContext(ctx, query, args...)
}

func TestSSMHostLoaderMigrations458And459PartialIndexesLive(t *testing.T) {
	ctx, database := openSSMHostProofDB(t)
	seedSSMHostProofFixture(ctx, t, database)

	loader, err := ssmhost.NewLoader(sqlQueryer{DB: database})
	if err != nil {
		t.Fatalf("ssmhost.NewLoader: %v", err)
	}

	// Functional verification of case-insensitive name + escaped prefix + host tuple filters.
	apps, trunc, err := loader.ListActiveApplicationFactEnvelopes(ctx, ssmhost.PackageFilter{
		Names:                []string{"apache-tomcat"},
		NamePrefixes:         []string{"apache_tomcat-"},
		CaseInsensitiveNames: true,
		Limit:                50,
	})
	if err != nil || trunc {
		t.Fatalf("ListActiveApplicationFactEnvelopes = (%d, %v, %v), want (2, false, nil)", len(apps), trunc, err)
	}
	gotAppIDs := []string{apps[0].FactID, apps[1].FactID}
	slices.Sort(gotAppIDs)
	if !slices.Equal(gotAppIDs, []string{"ssm-app-target-1", "ssm-app-target-2"}) {
		t.Fatalf("ListActiveApplicationFactEnvelopes IDs = %v, want [ssm-app-target-1 ssm-app-target-2]", gotAppIDs)
	}

	hostsByID, truncHost, err := loader.ListSSMHostFactEnvelopes(ctx, []string{"i-target-1"}, 50)
	if err != nil || truncHost || len(hostsByID) != 2 {
		t.Fatalf("ListSSMHostFactEnvelopes = (len=%d, trunc=%v, err=%v), want (2, false, nil)", len(hostsByID), truncHost, err)
	}

	hostsByTuple, truncTuple, err := loader.ListActiveSSMHostEnvelopesByHosts(ctx, []cloud.SSMHostTuple{
		{Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-target-1"},
	}, 50)
	if err != nil || truncTuple || len(hostsByTuple) != 2 {
		t.Fatalf("ListActiveSSMHostEnvelopesByHosts = (len=%d, trunc=%v, err=%v), want (2, false, nil)", len(hostsByTuple), truncTuple, err)
	}

	silent, truncSilent, err := loader.ListSSMHostFactEnvelopes(ctx, []string{"i-target-silent"}, 50)
	if err != nil || truncSilent || len(silent) != 1 {
		t.Fatalf("silent host = (len=%d, trunc=%v, err=%v), want (1, false, nil)", len(silent), truncSilent, err)
	}

	// Verify EXPLAIN (ANALYZE, BUFFERS) plans on PG18 under BOTH force_custom_plan and force_generic_plan.
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("database.Conn: %v", err)
	}
	defer func() {
		_, _ = conn.ExecContext(ctx, "SET plan_cache_mode = auto")
		_ = conn.Close()
	}()

	type planCase struct {
		name                string
		build               func() (string, []any, error)
		customWantAnyIndex  []string
		genericWantAnyIndex []string
		customWantSub       []string
		genericWantSub      []string
		forbidSub           []string
	}
	ssmInstanceIndexes := []string{ssmHostInstanceLookupIndex, ssmHostInstanceIndex}
	cases := []planCase{
		{
			name: "458_app_exact_name",
			build: func() (string, []any, error) {
				return ssmhost.BuildActiveApplicationFactsSQL(ssmhost.PackageFilter{
					Names:                []string{"apache-tomcat"},
					CaseInsensitiveNames: true,
					Limit:                50,
				}, "", 51)
			},
			customWantAnyIndex:  []string{ssmHostAppNameLookupIndex},
			genericWantAnyIndex: []string{ssmHostAppNameLookupIndex},
		},
		{
			name: "458_app_prefix_like",
			build: func() (string, []any, error) {
				return ssmhost.BuildActiveApplicationFactsSQL(ssmhost.PackageFilter{
					NamePrefixes: []string{"apache-tomcat", "apache_tomcat-"},
					Limit:        50,
				}, "", 51)
			},
			customWantAnyIndex: []string{ssmHostAppNameLookupIndex},
			customWantSub:      []string{"~>=~", "~<~"},
			// Under force_generic_plan, LIKE $k cannot derive constant text_pattern_ops
			// ~>=~/~<~ bounds (which is why loader.queryPage pins pgx.QueryExecModeCacheDescribe);
			// verify generic mode still avoids Seq Scan on fact_records.
			genericWantSub: nil,
		},
		{
			name: "459_host_instance_ids",
			build: func() (string, []any, error) {
				return ssmhost.BuildActiveHostFactsSQL(ssmhost.Filter{
					InstanceIDs: []string{"i-target-1"},
					Limit:       50,
				}, "", 51)
			},
			// Migration 461 (fact_records_ssm_host_instance_idx) shares the same
			// partial predicate on (aws_ssm_host_application, aws_ssm_host_platform)
			// with instance_id leading, so PG18 legitimately selects either 459 or 461.
			customWantAnyIndex:  ssmInstanceIndexes,
			genericWantAnyIndex: ssmInstanceIndexes,
			forbidSub:           []string{"fact_records_scope_generation_idx"},
		},
		{
			name: "459_host_silent_generation_walk",
			build: func() (string, []any, error) {
				return ssmhost.BuildActiveHostFactsSQL(ssmhost.Filter{
					InstanceIDs: []string{"i-target-silent"},
					Limit:       50,
				}, "", 51)
			},
			customWantAnyIndex:  ssmInstanceIndexes,
			genericWantAnyIndex: ssmInstanceIndexes,
			forbidSub:           []string{"fact_records_scope_generation_idx"},
		},
		{
			name: "459_host_single_kind_instance_ids",
			build: func() (string, []any, error) {
				return ssmhost.BuildActiveHostFactsSQL(ssmhost.Filter{
					FactKinds:   []string{cloud.SSMHostPlatformFactKind},
					InstanceIDs: []string{"i-target-1"},
					Limit:       50,
				}, "", 51)
			},
			customWantAnyIndex:  ssmInstanceIndexes,
			genericWantAnyIndex: ssmInstanceIndexes,
			forbidSub:           []string{"fact_records_scope_generation_idx"},
		},
		{
			name: "459_host_tuples",
			build: func() (string, []any, error) {
				return ssmhost.BuildActiveHostFactsSQL(ssmhost.Filter{
					Hosts: []cloud.SSMHostTuple{
						{Partition: "aws", AccountID: "111111111111", Region: "us-east-1", InstanceID: "i-target-1"},
					},
					Limit: 50,
				}, "", 51)
			},
			customWantAnyIndex:  ssmInstanceIndexes,
			genericWantAnyIndex: ssmInstanceIndexes,
			forbidSub:           []string{"fact_records_scope_generation_idx"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query, args, buildErr := tc.build()
			if buildErr != nil {
				t.Fatalf("build SQL: %v", buildErr)
			}
			for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
				plan := explainPreparedPlan(ctx, t, conn, "ssmhost_"+tc.name+"_"+mode, mode, query, args)
				t.Logf("%s (%s) EXPLAIN (ANALYZE, BUFFERS):\n%s", tc.name, mode, plan)
				if strings.Contains(plan, "Seq Scan on fact_records") {
					t.Fatalf("%s (%s) fell back to Seq Scan on fact_records:\n%s", tc.name, mode, plan)
				}
				for _, bad := range tc.forbidSub {
					if strings.Contains(plan, bad) {
						t.Fatalf("%s (%s) fell back to forbidden index/operator %q:\n%s", tc.name, mode, bad, plan)
					}
				}
				wantIndexes := tc.customWantAnyIndex
				wants := tc.customWantSub
				if mode == "force_generic_plan" {
					wantIndexes = tc.genericWantAnyIndex
					wants = tc.genericWantSub
				}
				if len(wantIndexes) > 0 && !planUsesAnyIndexScan(plan, wantIndexes) {
					t.Fatalf("%s (%s) EXPLAIN did not use an index scan on any of %v:\n%s", tc.name, mode, wantIndexes, plan)
				}
				for _, sub := range wants {
					if !strings.Contains(plan, sub) {
						t.Fatalf("%s (%s) EXPLAIN missing %q:\n%s", tc.name, mode, sub, plan)
					}
				}
			}
		})
	}
}

func planUsesAnyIndexScan(plan string, indexNames []string) bool {
	for _, idx := range indexNames {
		if strings.Contains(plan, "Index Scan using "+idx) ||
			strings.Contains(plan, "Index Only Scan using "+idx) ||
			strings.Contains(plan, "Bitmap Index Scan on "+idx) {
			return true
		}
	}
	return false
}
