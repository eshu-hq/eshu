// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// TestCloudResourceOriginStampedDifferentialLive is the #12444 proof: after
// the production origin materializer expands active identity/tfstate facts
// into cloud_resource_origin_inputs, the fully stamped summary and list
// builders return results identical to the shipped legacy fact-backed
// builders across every origin leg, key normalization, tombstone,
// supersession, and caller-grant shape — including the grant-exactness
// counterexample (newest identity in an ungranted scope, older granted
// candidate) that disproved scalar origin stamps. Both builders are the
// shipped ones, never hand copies.
func TestCloudResourceOriginStampedDifferentialLive(t *testing.T) {
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)

	const (
		scopeCloud = "aws:cloud:111122223333:us-east-1:s3"
		scopeOther = "aws:cloud:999988887777:eu-west-1:s3"
		scopeTF    = "repository-scope:tf-12444"
		scopeRepo  = "repository-scope:infra-12444"
	)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %.70q: %v", query, err)
		}
	}
	seedScope := func(scopeID, kind, sourceKey, activeGen string, gens map[string]string) {
		t.Helper()
		exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, $2, 'aws', $3, 'aws', $1, now(), now(), 'active', NULL)`, scopeID, kind, sourceKey)
		for gen, status := range gens {
			exec(`INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, $3, now(), now(), 'snapshot')`, gen, scopeID, status)
		}
		exec(`UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, activeGen, scopeID)
	}
	seedScope(scopeCloud, "aws_cloud", "aws:111122223333", "gen-cloud", map[string]string{"gen-cloud": "active", "gen-cloud-old": "superseded"})
	seedScope(scopeOther, "aws_cloud", "aws:999988887777", "gen-other", map[string]string{"gen-other": "active", "gen-other-2": "pending"})
	seedScope(scopeTF, "repository", "repository:tf-12444", "gen-tf", map[string]string{"gen-tf": "active"})
	seedScope(scopeRepo, "repository", "repository:infra-12444", "gen-repo", map[string]string{"gen-repo": "active"})

	base := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	insertFactAt := func(id, scopeID, gen, kind string, tombstone bool, observed time.Time, payload map[string]any) {
		t.Helper()
		b, _ := json.Marshal(payload)
		exec(`INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, $4, $1, '1.0.0', 'aws', 1, 'observed', 'aws', $1, $5, $5, $6, $7::jsonb, fact_domain_family($4))`,
			id, scopeID, gen, kind, observed, tombstone, string(b))
	}
	insertFact := func(id, scopeID, gen, kind string, tombstone bool, payload map[string]any) {
		insertFactAt(id, scopeID, gen, kind, tombstone, base, payload)
	}

	type ownerFixture struct {
		uid, arn, resourceID, ownerOrigin, scopeID, gen string
	}
	owners := []ownerFixture{
		{uid: "u-uid-applied", arn: "arn:aws:s3:::u-uid-applied", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-raw-declared", arn: "arn:aws:s3:::u-raw-declared", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-azure", resourceID: "/subscriptions/AbC/resourceGroups/RG/providers/Microsoft.Storage/storageAccounts/sa1", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-gcp", resourceID: "//compute.googleapis.com/projects/p1/zones/z1/instances/i1", scopeID: scopeCloud, gen: "gen-cloud"},
		// A GCP-shaped identity carried in arn: raw identity equals tf-gcp's
		// tfstate_mc key, but the multi-cloud leg admits only owners with no
		// arn, so it must stay in the observed list on both builders. The
		// group-summary state join has no arn guard; there the differential
		// only requires the two builders to agree.
		{uid: "u-mc-arn", arn: "//compute.googleapis.com/projects/p1/zones/z1/instances/i1", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-tf-arn", arn: "arn:aws:ec2:us-east-1:111122223333:instance/i-tf", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-tf-idonly", resourceID: "id-only-12444", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-data-mode", arn: "arn:aws:s3:::u-data-mode", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-tf-tomb", arn: "arn:aws:ec2:us-east-1:111122223333:instance/i-tf-tomb", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-tomb-id", arn: "arn:aws:s3:::u-tomb-id", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-superseded-id", arn: "arn:aws:s3:::u-superseded-id", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-multi", arn: "arn:aws:s3:::u-multi", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-observed", arn: "arn:aws:s3:::u-observed", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-owner-declared", arn: "arn:aws:s3:::u-owner-declared", ownerOrigin: "declared", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-arb", arn: "arn:aws:s3:::u-arb", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-repo-live", arn: "arn:aws:s3:::u-repo-live", scopeID: scopeRepo, gen: "gen-repo"},
		{uid: "u-ws", arn: "arn:aws:s3:::u-ws", scopeID: scopeCloud, gen: "gen-cloud"},
		{uid: "u-ws-origin", arn: "arn:aws:s3:::u-ws-origin", scopeID: scopeCloud, gen: "gen-cloud"},
	}
	for _, fx := range owners {
		origin := fx.ownerOrigin
		if origin == "" {
			origin = "observed"
		}
		row := map[string]any{
			"uid": fx.uid, "resource_type": "aws_s3_bucket", "collector_kind": "aws",
			"region": "us-east-1", "account_id": "111122223333",
			"source_fact_id": "src-" + fx.uid, "management_origin": origin,
			"scope_id": fx.scopeID, "generation_id": fx.gen,
			"source_is_tombstone": false, "source_payload_appsync_key": false,
		}
		if fx.arn != "" {
			row["arn"] = fx.arn
		}
		if fx.resourceID != "" {
			row["resource_id"] = fx.resourceID
		}
		rowJSON, _ := json.Marshal(row)
		exec(`INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ($1, 'order:' || $1, $2::jsonb, now())`, fx.uid, string(rowJSON))
		insertFact("src-"+fx.uid, fx.scopeID, fx.gen, "aws_resource", false,
			map[string]any{"resource_type": "aws_s3_bucket", "arn": fx.arn})
	}
	identity := func(id, scopeID, gen string, tomb bool, at time.Time, uid, raw, origin string) {
		insertFactAt(id, scopeID, gen, "reducer_cloud_resource_identity", tomb, at,
			map[string]any{"cloud_resource_uid": uid, "raw_identity": raw, "management_origin": origin})
	}
	identity("id-uid", scopeCloud, "gen-cloud", false, base, "u-uid-applied", "", "applied")
	identity("id-raw", scopeCloud, "gen-cloud", false, base, "u-someone-else", "arn:aws:s3:::u-raw-declared", "declared")
	identity("id-azure", scopeCloud, "gen-cloud", false, base, "", "/SUBSCRIPTIONS/abc/resourcegroups/rg/providers/microsoft.storage/storageaccounts/sa1", "declared")
	identity("id-tomb", scopeCloud, "gen-cloud", true, base, "u-tomb-id", "", "applied")
	identity("id-superseded", scopeCloud, "gen-cloud-old", false, base, "u-superseded-id", "", "applied")
	identity("id-multi-new", scopeOther, "gen-other", false, base.Add(2*time.Hour), "u-multi", "", "declared")
	identity("id-multi-old", scopeCloud, "gen-cloud", false, base.Add(time.Hour), "u-multi", "", "applied")
	identity("id-arb", scopeCloud, "gen-cloud", false, base, "u-arb", "", "custom-origin")
	// Whitespace-padded uid and origin: indexed predicates equality-
	// match RAW jsonb values (migrations 118/468/470) and the
	// materializer stores raw, so a padded uid matches on NEITHER side
	// and parity still holds. The second case keeps an exact uid with
	// a padded origin: both sides trim only in SELECT output, so the
	// group path resolves declared identically.
	identity("id-ws", scopeCloud, "gen-cloud", false, base, "  u-ws  ", "", "  applied  ")
	identity("id-ws-origin", scopeCloud, "gen-cloud", false, base, "u-ws-origin", "", "  declared  ")
	tfstate := func(id string, payload map[string]any) {
		insertFact(id, scopeTF, "gen-tf", "terraform_state_resource", false, payload)
	}
	tfstate("tf-gcp", map[string]any{"mode": "managed", "attributes": map[string]any{
		"self_link": "https://www.googleapis.com/compute/v1/projects/p1/zones/z1/instances/i1",
	}})
	tfstate("tf-arn", map[string]any{"mode": "managed", "config_repo_id": "repository:infra-12444", "attributes": map[string]any{
		"arn": "arn:aws:ec2:us-east-1:111122223333:instance/i-tf",
	}})
	tfstate("tf-idonly", map[string]any{"mode": "managed", "attributes": map[string]any{"id": "id-only-12444"}})
	// A tombstoned state fact is no evidence: u-tf-tomb has no other origin
	// signal, so it must stay observed on both builders (#12565).
	insertFact("tf-arn-tomb", scopeTF, "gen-tf", "terraform_state_resource", true, map[string]any{"mode": "managed", "attributes": map[string]any{
		"arn": "arn:aws:ec2:us-east-1:111122223333:instance/i-tf-tomb",
	}})
	tfstate("tf-data", map[string]any{"mode": "data", "attributes": map[string]any{"arn": "arn:aws:s3:::u-data-mode"}})

	seedOriginStampedEdgeOwners(t, exec, insertFact, scopeCloud, scopeOther)

	// Production backfill + materializer record both markers.
	if _, err := (ownerstore.CloudResourceStampBackfiller{DB: storagepostgres.SQLDB{DB: db}}).Run(ctx); err != nil {
		t.Fatalf("stamp backfill: %v", err)
	}
	materializer := ownerstore.CloudResourceOriginMaterializer{DB: storagepostgres.SQLDB{DB: db}}
	mat, err := materializer.Run(ctx)
	if err != nil {
		t.Fatalf("origin materialize: %v", err)
	}
	if mat.RowsUpserted == 0 || mat.AlreadyComplete {
		t.Fatalf("materialize result = %+v, want fresh upserts", mat)
	}
	again, err := materializer.Run(ctx)
	if err != nil || !again.AlreadyComplete || again.RowsUpserted != 0 {
		t.Fatalf("materialize re-run = %+v, %v; want idempotent already-complete", again, err)
	}
	var legCounts []string
	rows, err := db.QueryContext(ctx, `SELECT leg || '=' || count(*) FROM cloud_resource_origin_inputs GROUP BY leg ORDER BY leg`)
	if err != nil {
		t.Fatalf("leg counts: %v", err)
	}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan leg count: %v", err)
		}
		legCounts = append(legCounts, v)
	}
	_ = rows.Close()
	t.Logf("origin input legs: %s", strings.Join(legCounts, " "))

	runSummary := func(sqlText string, args []any) (map[string]int64, int64) {
		t.Helper()
		rs, err := db.QueryContext(ctx, sqlText, args...)
		if err != nil {
			t.Fatalf("run summary: %v\n%s", err, sqlText)
		}
		defer func() { _ = rs.Close() }()
		groups := map[string]int64{}
		var total int64
		for rs.Next() {
			var key string
			var count, tot int64
			if err := rs.Scan(&key, &count, &tot); err != nil {
				t.Fatalf("scan summary: %v", err)
			}
			groups[key] = count
			total = tot
		}
		if err := rs.Err(); err != nil {
			t.Fatalf("iterate summary: %v", err)
		}
		return groups, total
	}
	differential := func(name string, filter CloudResourceSummaryFilter) (map[string]int64, int64) {
		t.Helper()
		legacySQL, legacyArgs := buildCloudResourceSummaryQueryWithMatches(filter, cloudResourceFactMatches{})
		if !strings.Contains(legacySQL, "JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'") {
			t.Fatalf("%s: legacy builder drifted from fact-join shape:\n%s", name, legacySQL)
		}
		stampedSQL, stampedArgs := buildCloudResourceSummaryOriginStampedQueryWithMatches(filter, cloudResourceFactMatches{})
		if strings.Contains(stampedSQL, "fact_records") {
			t.Fatalf("%s: fully stamped builder reads fact_records:\n%s", name, stampedSQL)
		}
		lg, lt := runSummary(legacySQL, legacyArgs)
		sg, st := runSummary(stampedSQL, stampedArgs)
		if !reflect.DeepEqual(lg, sg) || lt != st {
			t.Fatalf("%s: legacy = %v total %d, stamped = %v total %d", name, lg, lt, sg, st)
		}
		return lg, lt
	}
	runList := func(sqlText string, args []any) []string {
		t.Helper()
		rs, err := db.QueryContext(ctx, sqlText, args...)
		if err != nil {
			t.Fatalf("run list: %v\n%s", err, sqlText)
		}
		defer func() { _ = rs.Close() }()
		var uids []string
		for rs.Next() {
			var uid, rt string
			if err := rs.Scan(&uid, &rt); err != nil {
				t.Fatalf("scan list: %v", err)
			}
			uids = append(uids, uid)
		}
		if err := rs.Err(); err != nil {
			t.Fatalf("iterate list: %v", err)
		}
		return uids
	}
	listDifferential := func(name string, filter CloudResourceListPageFilter) []string {
		t.Helper()
		legacySQL, legacyArgs := buildCloudResourceOriginListQueryWithMatches(filter, cloudResourceFactMatches{})
		stampedSQL, stampedArgs := buildCloudResourceOriginListQuery(filter, cloudResourceFactMatches{}, true, true)
		if strings.Contains(stampedSQL, "fact_records") {
			t.Fatalf("%s: fully stamped list reads fact_records:\n%s", name, stampedSQL)
		}
		legacy := runList(legacySQL, legacyArgs)
		stamped := runList(stampedSQL, stampedArgs)
		if !reflect.DeepEqual(legacy, stamped) {
			t.Fatalf("%s: legacy uids = %v, stamped uids = %v", name, legacy, stamped)
		}
		return legacy
	}

	cloudOnly := CloudResourceSummaryFilter{Limit: 50, AllowedScopeIDs: []string{scopeCloud}}
	grantShapes := map[string]CloudResourceSummaryFilter{
		"all_scopes":        {Limit: 50, AllScopes: true},
		"cloud_only":        cloudOnly,
		"cloud_plus_other":  {Limit: 50, AllowedScopeIDs: []string{scopeCloud, scopeOther}},
		"cloud_plus_tf":     {Limit: 50, AllowedScopeIDs: []string{scopeCloud, scopeTF}},
		"cloud_plus_config": {Limit: 50, AllowedScopeIDs: []string{scopeCloud}, AllowedRepositoryIDs: []string{"repository:infra-12444"}},
		"repo_source_key":   {Limit: 50, AllowedRepositoryIDs: []string{"repository:infra-12444"}},
		"empty":             {Limit: 50},
	}
	for shape, base := range grantShapes {
		for _, groupBy := range []string{"management_origin", "resource_type"} {
			f := base
			f.GroupBy = groupBy
			differential(shape+"/group_"+groupBy, f)
		}
		for _, origin := range []string{"applied", "declared", "observed", "unknown", "custom-origin"} {
			f := base
			f.GroupBy = "resource_type"
			f.ManagementOrigin = origin
			differential(shape+"/origin_"+origin, f)
		}
	}
	assertOriginStampedGroupShapes(t, differential, grantShapes)
	// Grant-exactness spot checks (the scalar-stamp counterexample).
	allOrigin := grantShapes["all_scopes"]
	allOrigin.GroupBy = "management_origin"
	groups, _ := differential("spot/all", allOrigin)
	if groups["declared"] == 0 || groups["applied"] == 0 || groups["observed"] == 0 || groups["custom-origin"] != 1 {
		t.Fatalf("all-scope origin groups = %v, want declared/applied/observed present and custom-origin=1", groups)
	}
	multiApplied := cloudOnly
	multiApplied.GroupBy = "resource_type"
	multiApplied.ManagementOrigin = "applied"
	if _, total := differential("spot/multi-cloud-only-applied", multiApplied); total == 0 {
		t.Fatal("cloud-only applied total = 0, want u-multi counted via older granted identity")
	}
	appliedAll := listDifferential("list/applied/all", CloudResourceListPageFilter{ManagementOrigin: "applied", Limit: 50, AllScopes: true})
	if containsString(appliedAll, "u-ws") {
		t.Fatalf("list applied all = %v, whitespace-padded uid must match neither raw builder (118 equality)", appliedAll)
	}
	if !containsString(appliedAll, "u-uid-applied") || !containsString(appliedAll, "u-tf-arn") || !containsString(appliedAll, "u-gcp") {
		t.Fatalf("list applied all = %v, want uid/tf-arn/gcp owners", appliedAll)
	}
	if containsString(appliedAll, "u-tf-idonly") {
		t.Fatalf("list applied includes u-tf-idonly: scan-vs-lateral divergence not preserved: %v", appliedAll)
	}
	if containsString(appliedAll, "u-tf-tomb") {
		t.Fatalf("list applied all = %v, tombstoned tfstate arn must not count as applied", appliedAll)
	}
	observedAll := listDifferential("list/observed/all", CloudResourceListPageFilter{ManagementOrigin: "observed", Limit: 50, AllScopes: true})
	if !containsString(observedAll, "u-tf-tomb") {
		t.Fatalf("list observed all = %v, want tombstone-only u-tf-tomb", observedAll)
	}
	appliedGroups, _ := differential("spot/tombstoned-tfstate-applied", func() CloudResourceSummaryFilter {
		f := grantShapes["all_scopes"]
		f.GroupBy = "resource_type"
		f.ManagementOrigin = "applied"
		return f
	}())
	var appliedSummed int64
	for _, n := range appliedGroups {
		appliedSummed += n
	}
	if appliedSummed != int64(len(appliedAll)) {
		t.Fatalf("applied summary = %v, want %d in total like the applied list %v", appliedGroups, len(appliedAll), appliedAll)
	}
	for _, origin := range []string{"declared", "observed"} {
		listDifferential("list/"+origin+"/all", CloudResourceListPageFilter{ManagementOrigin: origin, Limit: 50, AllScopes: true})
		listDifferential("list/"+origin+"/cloud", CloudResourceListPageFilter{ManagementOrigin: origin, Limit: 50, AllowedScopeIDs: []string{scopeCloud}})
	}
	assertObservedListTfstateGrants(t, listDifferential, scopeCloud, scopeTF)
	listDifferential("list/applied/config", CloudResourceListPageFilter{
		ManagementOrigin: "applied", Limit: 50,
		AllowedScopeIDs: []string{scopeCloud}, AllowedRepositoryIDs: []string{"repository:infra-12444"},
	})

	// Generic-plan guard (#12444 P1): under force_generic_plan the
	// stamped managed candidate arms must still prove the partial
	// managed index predicate from the literal IN list, not fall back
	// to a sequential scan of the inputs table.
	func() {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("generic-plan conn: %v", err)
		}
		defer func() { _ = conn.Close() }()
		for _, stmt := range []string{"SET plan_cache_mode = 'force_generic_plan'", "SET enable_seqscan = off"} {
			if _, err := conn.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("generic-plan %q: %v", stmt, err)
			}
		}
		explainGeneric := func(name, sqlText string, args []any) {
			t.Helper()
			rs, err := conn.QueryContext(ctx, "EXPLAIN "+sqlText, args...)
			if err != nil {
				t.Fatalf("%s generic explain: %v", name, err)
			}
			defer func() { _ = rs.Close() }()
			var lines []string
			for rs.Next() {
				var line string
				if err := rs.Scan(&line); err != nil {
					t.Fatalf("%s generic explain scan: %v", name, err)
				}
				lines = append(lines, line)
			}
			plan := strings.Join(lines, "\n")
			if !strings.Contains(plan, "cloud_resource_origin_inputs_managed_idx") {
				t.Fatalf("%s generic plan does not use the managed partial index:\n%s", name, plan)
			}
			if strings.Contains(plan, "Seq Scan on cloud_resource_origin_inputs") {
				t.Fatalf("%s generic plan seq-scans origin inputs:\n%s", name, plan)
			}
		}
		declaredSummary, declaredSummaryArgs := buildCloudResourceSummaryOriginStampedQueryWithMatches(
			CloudResourceSummaryFilter{GroupBy: "resource_type", ManagementOrigin: "declared", Limit: 50, AllScopes: true}, cloudResourceFactMatches{})
		explainGeneric("summary(declared)", declaredSummary, declaredSummaryArgs)
		declaredList, declaredListArgs := buildCloudResourceOriginListQuery(
			CloudResourceListPageFilter{ManagementOrigin: "declared", Limit: 50, AllScopes: true}, cloudResourceFactMatches{}, true, true)
		explainGeneric("list(declared)", declaredList, declaredListArgs)
	}()

	// Owning-repo candidate batch: legacy vs stamped liveness must agree
	// (origin for that surface is enforced post-Enrich, unchanged here).
	batchFilter := CloudResourceSummaryFilter{GroupBy: "resource_type", Limit: 50, AllScopes: true}
	legacyBatch, legacyBatchArgs := buildCloudResourceOwningRepoSummaryBatchQuery(batchFilter, cloudResourceFactMatches{}, "", "", 500)
	stampedBatch, stampedBatchArgs := buildCloudResourceOwningRepoSummaryStampedBatchQuery(batchFilter, cloudResourceFactMatches{}, "", "", 500)
	if a, b := scanBatchUIDs(t, ctx, db, legacyBatch, legacyBatchArgs), scanBatchUIDs(t, ctx, db, stampedBatch, stampedBatchArgs); !reflect.DeepEqual(a, b) {
		t.Fatalf("owning-repo batch legacy = %v, stamped = %v", a, b)
	}

	// Round-2 indexed-predicate guards: with sequential scans priced
	// out, the legacy applied list must ride all three shipped
	// expression indexes (470 owner managed origin, 118 admission
	// uid, 468 identity origin+raw) — only possible while those
	// predicates stay raw — and the stamped owning-repo batch must
	// page owners on the page index with verdicts inside its lateral.
	func() {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("indexed-predicate conn: %v", err)
		}
		defer func() { _ = conn.Close() }()
		if _, err := conn.ExecContext(ctx, "SET enable_seqscan = off"); err != nil {
			t.Fatalf("disable seqscan: %v", err)
		}
		explainOn := func(name, sqlText string, args []any, wants, banned []string) {
			t.Helper()
			rs, err := conn.QueryContext(ctx, "EXPLAIN "+sqlText, args...)
			if err != nil {
				t.Fatalf("%s explain: %v", name, err)
			}
			defer func() { _ = rs.Close() }()
			var lines []string
			for rs.Next() {
				var line string
				if err := rs.Scan(&line); err != nil {
					t.Fatalf("%s explain scan: %v", name, err)
				}
				lines = append(lines, line)
			}
			plan := strings.Join(lines, "\n")
			for _, want := range wants {
				if !strings.Contains(plan, want) {
					t.Fatalf("%s plan does not use %s:\n%s", name, want, plan)
				}
			}
			for _, bad := range banned {
				if strings.Contains(plan, bad) {
					t.Fatalf("%s plan contains %q:\n%s", name, bad, plan)
				}
			}
		}
		legacyApplied, legacyAppliedArgs := buildCloudResourceOriginListQueryWithMatches(
			CloudResourceListPageFilter{ManagementOrigin: "applied", Limit: 50, AllScopes: true}, cloudResourceFactMatches{})
		explainOn("legacy list(applied)", legacyApplied, legacyAppliedArgs,
			[]string{
				"graph_node_owner_cloud_resource_managed_origin_idx",
				"fact_records_cloud_retract_admission_uid_idx",
				"fact_records_cloud_resource_identity_origin_raw_idx",
			},
			[]string{"Seq Scan on graph_node_owner"})
		explainOn("stamped owning-repo batch", stampedBatch, stampedBatchArgs,
			[]string{"graph_node_owner_cloud_resource_page_idx"},
			[]string{"Seq Scan on graph_node_owner"})
	}()

	// Supersede the other scope: its newest declared identity for u-multi
	// leaves the active set; repair prunes its leg and both builders fall
	// back to the older granted applied identity.
	exec(`UPDATE scope_generations SET status = 'superseded' WHERE generation_id = 'gen-other'`)
	exec(`UPDATE scope_generations SET status = 'active' WHERE generation_id = 'gen-other-2'`)
	exec(`UPDATE ingestion_scopes SET active_generation_id = 'gen-other-2' WHERE scope_id = $1`, scopeOther)
	repair, err := materializer.Run(ctx)
	if err != nil {
		t.Fatalf("repair after supersede: %v", err)
	}
	if repair.RowsPruned == 0 {
		t.Fatalf("repair after supersede pruned 0 rows, want other-scope legs pruned: %+v", repair)
	}
	differential("post-supersede/all", allOrigin)
	appliedPost := listDifferential("list/applied/post-supersede", CloudResourceListPageFilter{ManagementOrigin: "applied", Limit: 50, AllScopes: true})
	if !containsString(appliedPost, "u-multi") {
		t.Fatalf("post-supersede applied list = %v, want u-multi via older granted identity", appliedPost)
	}
}

func scanBatchUIDs(t *testing.T, ctx context.Context, db *sql.DB, sqlText string, args []any) []string {
	t.Helper()
	rs, err := db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		t.Fatalf("run owning-repo batch: %v\n%s", err, sqlText)
	}
	defer func() { _ = rs.Close() }()
	var uids []string
	for rs.Next() {
		var uid, rt, origin, group string
		if err := rs.Scan(&uid, &rt, &origin, &group); err != nil {
			t.Fatalf("scan owning-repo batch: %v", err)
		}
		uids = append(uids, uid)
	}
	if err := rs.Err(); err != nil {
		t.Fatalf("iterate owning-repo batch: %v", err)
	}
	return uids
}
