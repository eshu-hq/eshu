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

// TestCloudResourceSummaryStampedDifferentialLive is the #12438 arbiter
// proof: on a disposable Postgres, the stamped summary query and the legacy
// fact-join query return identical groups and totals across every
// production-reachable liveness fixture (superseded generation, tombstoned
// winner, AppSync payload in both directions, deleted scope, inactive
// generation, shared uid with a superseded winner, in-grant and
// out-of-grant scoped callers), plus the fail-closed unstamped row and its
// stamp backfill (idempotence, marker gating, fail-closed before the
// marker). The old query comes from the shipped legacy builder, never a
// hand copy; the prefix guard below fails if that builder drifts away from
// the fact-join shape the differential claims to compare against.
func TestCloudResourceSummaryStampedDifferentialLive(t *testing.T) {
	db, ctx := openCloudResourceDisposableQueryLiveDB(t)

	const (
		scopeA     = "aws:cloud:111122223333:us-east-1:s3" // active gen a2; a1 superseded
		scopeRepo  = "repository-scope:infra-12438"        // repository kind, source_key repository:infra-12438
		scopeOther = "aws:cloud:999988887777:eu-west-1:s3" // live, granted to nobody below
		scopePend  = "aws:cloud:111122223333:us-east-1:ec2"
		scopeGone  = "aws:cloud:deleted-scope"
	)
	seedScope := func(scopeID, kind, sourceKey, activeGen string, gens map[string]string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ($1, $2, 'aws', $3, 'aws', $1, now(), now(), 'active', NULL)`, scopeID, kind, sourceKey); err != nil {
			t.Fatalf("insert scope %s: %v", scopeID, err)
		}
		for gen, status := range gens {
			if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (generation_id, scope_id, status, observed_at, ingested_at, trigger_kind)
VALUES ($1, $2, $3, now(), now(), 'snapshot')`, gen, scopeID, status); err != nil {
				t.Fatalf("insert generation %s: %v", gen, err)
			}
		}
		if _, err := db.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $1 WHERE scope_id = $2`, activeGen, scopeID); err != nil {
			t.Fatalf("activate scope %s: %v", scopeID, err)
		}
	}
	seedScope(scopeA, "aws_cloud", "aws:111122223333", "gen-a2", map[string]string{"gen-a1": "superseded", "gen-a2": "active"})
	seedScope(scopeRepo, "repository", "repository:infra-12438", "gen-repo", map[string]string{"gen-repo": "active"})
	seedScope(scopeOther, "aws_cloud", "aws:999988887777", "gen-other", map[string]string{"gen-other": "active"})
	seedScope(scopePend, "aws_cloud", "aws:111122223333", "gen-pend", map[string]string{"gen-pend": "pending"})
	// Deleted-scope fixture: seed then delete after its fact lands, so the
	// FK cascade removes the generation and fact exactly as production
	// scope deletion does; the owner row outlives both.
	seedScope(scopeGone, "aws_cloud", "aws:111122223333", "gen-gone", map[string]string{"gen-gone": "active"})

	insertFact := func(id, scopeID, gen, kind string, tombstone bool, payload map[string]any) {
		t.Helper()
		b, _ := json.Marshal(payload)
		if _, err := db.ExecContext(ctx, `
INSERT INTO fact_records (
  fact_id, scope_id, generation_id, fact_kind, stable_fact_key, schema_version,
  collector_kind, fencing_token, source_confidence, source_system, source_fact_key,
  observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES ($1, $2, $3, $4, $1, '1.0.0', 'aws', 1, 'observed', 'aws', $1, now(), now(), $5, $6::jsonb, fact_domain_family($4))`,
			id, scopeID, gen, kind, tombstone, string(b)); err != nil {
			t.Fatalf("insert fact %s: %v", id, err)
		}
	}
	type fixture struct {
		uid, resType, factID string
		stamps               map[string]any // nil = unstamped legacy row
	}
	stamped := func(scopeID, gen string, tomb, appsync bool) map[string]any {
		return map[string]any{
			"scope_id": scopeID, "generation_id": gen,
			"source_is_tombstone": tomb, "source_payload_appsync_key": appsync,
		}
	}
	fixtures := []fixture{
		{uid: "u-live-a", resType: "aws_s3_bucket", factID: "f-live-a", stamps: stamped(scopeA, "gen-a2", false, false)},
		{uid: "u-live-repo", resType: "aws_s3_bucket", factID: "f-live-repo", stamps: stamped(scopeRepo, "gen-repo", false, false)},
		{uid: "u-live-other", resType: "aws_s3_bucket", factID: "f-live-other", stamps: stamped(scopeOther, "gen-other", false, false)},
		{uid: "u-live-ec2", resType: "aws_ec2_instance", factID: "f-live-ec2", stamps: stamped(scopeA, "gen-a2", false, false)},
		{uid: "u-superseded", resType: "aws_s3_bucket", factID: "f-superseded", stamps: stamped(scopeA, "gen-a1", false, false)},
		{uid: "u-tombstoned", resType: "aws_s3_bucket", factID: "f-tombstoned", stamps: stamped(scopeA, "gen-a2", true, false)},
		{uid: "u-appsync-d1", resType: "aws_appsync_graphql_api", factID: "f-appsync-d1", stamps: stamped(scopeA, "gen-a2", false, true)},
		{uid: "u-appsync-d2", resType: "aws_appsync_api_key", factID: "f-appsync-d2", stamps: stamped(scopeA, "gen-a2", false, false)},
		{uid: "u-deleted-scope", resType: "aws_s3_bucket", factID: "f-deleted", stamps: stamped(scopeGone, "gen-gone", false, false)},
		{uid: "u-inactive-gen", resType: "aws_s3_bucket", factID: "f-inactive", stamps: stamped(scopePend, "gen-pend", false, false)},
		{uid: "u-shared", resType: "aws_s3_bucket", factID: "f-shared-winner", stamps: stamped(scopeA, "gen-a1", false, false)},
		{uid: "u-unstamped", resType: "aws_lambda_function", factID: "f-unstamped", stamps: nil},
		// Whitespace-padded AppSync payload: the legacy SQL compares
		// payload->>'resource_type' exactly, so the padded value names no
		// key and the row counts. The backfill stamp (same exact SQL
		// comparison) and the Go build-time verdict must agree, so this
		// fixture starts unstamped and lets the backfill stamp it.
		{uid: "u-appsync-padded", resType: "aws_appsync_graphql_api", factID: "f-appsync-padded", stamps: nil},
	}
	factScope := map[string][2]string{
		"f-live-a": {scopeA, "gen-a2"}, "f-live-repo": {scopeRepo, "gen-repo"},
		"f-live-other": {scopeOther, "gen-other"}, "f-live-ec2": {scopeA, "gen-a2"},
		"f-superseded": {scopeA, "gen-a1"}, "f-tombstoned": {scopeA, "gen-a2"},
		"f-appsync-d1": {scopeA, "gen-a2"}, "f-appsync-d2": {scopeA, "gen-a2"},
		"f-deleted": {scopeGone, "gen-gone"}, "f-inactive": {scopePend, "gen-pend"},
		"f-shared-winner": {scopeA, "gen-a1"}, "f-unstamped": {scopeA, "gen-a2"},
		"f-appsync-padded": {scopeA, "gen-a2"},
	}
	payloadFor := map[string]map[string]any{
		"f-appsync-d1":     {"resource_type": "aws_appsync_graphql_api", "data_type": "aws_appsync_api_key"},
		"f-appsync-d2":     {"resource_type": "aws_s3_bucket"},
		"f-appsync-padded": {"resource_type": " aws_appsync_api_key "},
	}
	for _, fx := range fixtures {
		sg := factScope[fx.factID]
		row := map[string]any{
			"uid": fx.uid, "resource_type": fx.resType, "collector_kind": "aws",
			"region": "us-east-1", "account_id": "111122223333",
			"arn": "arn:aws:s3:::" + fx.uid, "source_fact_id": fx.factID,
			"management_origin": "observed",
		}
		for k, v := range fx.stamps {
			row[k] = v
		}
		rowJSON, _ := json.Marshal(row)
		if _, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ($1, 'order:' || $1, $2::jsonb, now())`, fx.uid, string(rowJSON)); err != nil {
			t.Fatalf("insert owner %s: %v", fx.uid, err)
		}
		payload := payloadFor[fx.factID]
		if payload == nil {
			payload = map[string]any{"resource_type": fx.resType, "arn": "arn:aws:s3:::" + fx.uid}
		}
		insertFact(fx.factID, sg[0], sg[1], "aws_resource", fx.factID == "f-tombstoned", payload)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeGone); err != nil {
		t.Fatalf("delete scope %s: %v", scopeGone, err)
	}
	// Losing contributor for the shared uid: a live fact in an active scope
	// that lost the owner order-key race; both queries key on the winner.
	insertFact("f-shared-loser", scopeOther, "gen-other", "aws_resource", false,
		map[string]any{"resource_type": "aws_s3_bucket", "cloud_resource_uid": "u-shared", "arn": "arn:aws:s3:::u-shared"})
	// Identity fact so the management_origin differential exercises the
	// kind-filtered origin branch on both builders.
	insertFact("id-live-a", scopeA, "gen-a2", "reducer_cloud_resource_identity", false,
		map[string]any{"cloud_resource_uid": "u-live-a", "management_origin": "applied", "raw_identity": "arn:aws:s3:::u-live-a"})

	runSummary := func(sqlText string, args []any) (map[string]int64, int64) {
		t.Helper()
		rows, err := db.QueryContext(ctx, sqlText, args...)
		if err != nil {
			t.Fatalf("run summary: %v\n%s", err, sqlText)
		}
		defer func() { _ = rows.Close() }()
		groups := map[string]int64{}
		var total int64
		for rows.Next() {
			var key string
			var count, tot int64
			if err := rows.Scan(&key, &count, &tot); err != nil {
				t.Fatalf("scan summary row: %v", err)
			}
			groups[key] = count
			total = tot
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate summary rows: %v", err)
		}
		return groups, total
	}
	differential := func(name string, filter CloudResourceSummaryFilter) (map[string]int64, int64) {
		t.Helper()
		legacySQL, legacyArgs := buildCloudResourceSummaryQueryWithMatches(filter, cloudResourceFactMatches{})
		// Prefix guard: the differential's old query IS the shipped legacy
		// builder output; fail if it ever drifts from the fact-join shape.
		if !strings.HasPrefix(legacySQL, "WITH active_generations") ||
			!strings.Contains(legacySQL, "JOIN fact_records AS fact ON fact.fact_id = owner.winning_row->>'source_fact_id'") {
			t.Fatalf("%s: legacy builder no longer emits the fact-join query:\n%s", name, legacySQL)
		}
		stampedSQL, stampedArgs := buildCloudResourceSummaryStampedQueryWithMatches(filter, cloudResourceFactMatches{})
		legacyGroups, legacyTotal := runSummary(legacySQL, legacyArgs)
		stampedGroups, stampedTotal := runSummary(stampedSQL, stampedArgs)
		if !reflect.DeepEqual(legacyGroups, stampedGroups) || legacyTotal != stampedTotal {
			t.Fatalf("%s: legacy = %v total %d, stamped = %v total %d", name, legacyGroups, legacyTotal, stampedGroups, stampedTotal)
		}
		return legacyGroups, legacyTotal
	}

	// Fail-closed before backfill: without stamps or the marker, the stamped
	// builder must not count the unstamped row the legacy builder counts,
	// and the store must still serve the legacy path (marker gate).
	stampedReady, err := ownerstore.CloudResourceStampBackfillComplete(ctx, storagepostgres.SQLDB{DB: db})
	if err != nil || stampedReady {
		t.Fatalf("marker before backfill = %v, %v; want false, nil", stampedReady, err)
	}
	allScopes := CloudResourceSummaryFilter{GroupBy: "resource_type", Limit: 50, AllScopes: true}
	preSQL, preArgs := buildCloudResourceSummaryStampedQueryWithMatches(allScopes, cloudResourceFactMatches{})
	if preGroups, _ := runSummary(preSQL, preArgs); preGroups["aws_lambda_function"] != 0 {
		t.Fatalf("stamped builder counted unstamped row before backfill: %v", preGroups)
	}
	store := NewPostgresCloudResourceListStore(db)
	preMarker, err := store.SummarizeCloudResources(ctx, allScopes)
	if err != nil {
		t.Fatalf("SummarizeCloudResources before marker: %v", err)
	}
	// Live rows: s3 x3 (a, repo, other) + ec2 + unstamped lambda (legacy)
	// + the padded AppSync row, whose payload names no key exactly.
	if preMarker.Total != 6 {
		t.Fatalf("pre-marker summary total = %d groups %+v, want 6 via legacy path", preMarker.Total, preMarker.Groups)
	}

	// Stamp backfill: stamps the unstamped row from its winning fact,
	// records the marker, and is idempotent on re-run.
	backfiller := ownerstore.CloudResourceStampBackfiller{DB: storagepostgres.SQLDB{DB: db}}
	result, err := backfiller.Run(ctx)
	if err != nil {
		t.Fatalf("stamp backfill: %v", err)
	}
	if result.RowsStamped != 2 {
		t.Fatalf("stamp backfill stamped %d rows, want 2 (the unstamped lambda and the padded AppSync row)", result.RowsStamped)
	}
	// The padded payload stamps source_payload_appsync_key=false, matching
	// the legacy exact comparison and the Go build-time verdict.
	var paddedAppsyncStamp string
	if err := db.QueryRowContext(ctx, `
SELECT winning_row->>'source_payload_appsync_key'
FROM graph_node_owner WHERE uid = 'u-appsync-padded'`).Scan(&paddedAppsyncStamp); err != nil {
		t.Fatalf("read padded appsync stamp: %v", err)
	}
	if paddedAppsyncStamp != "false" {
		t.Fatalf("padded appsync stamp = %q, want false (exact comparison names no key)", paddedAppsyncStamp)
	}
	again, err := backfiller.Run(ctx)
	if err != nil || !again.AlreadyComplete {
		t.Fatalf("stamp backfill re-run = %+v, %v; want already-complete", again, err)
	}
	var genStamp, tombStamp, appsyncStamp string
	if err := db.QueryRowContext(ctx, `
SELECT winning_row->>'generation_id', winning_row->>'source_is_tombstone', winning_row->>'source_payload_appsync_key'
FROM graph_node_owner WHERE uid = 'u-unstamped'`).Scan(&genStamp, &tombStamp, &appsyncStamp); err != nil {
		t.Fatalf("read backfilled stamps: %v", err)
	}
	if genStamp != "gen-a2" || tombStamp != "false" || appsyncStamp != "false" {
		t.Fatalf("backfilled stamps = %q/%q/%q, want gen-a2/false/false", genStamp, tombStamp, appsyncStamp)
	}

	// Full differential after backfill, across caller shapes.
	groups, total := differential("all_scopes", allScopes)
	if total != 6 || groups["aws_s3_bucket"] != 3 || groups["aws_ec2_instance"] != 1 || groups["aws_lambda_function"] != 1 || groups["aws_appsync_graphql_api"] != 1 {
		t.Fatalf("all_scopes differential = %v total %d, want s3=3 ec2=1 lambda=1 appsync=1 total 6", groups, total)
	}
	differential("management_origin", CloudResourceSummaryFilter{GroupBy: "management_origin", Limit: 50, AllScopes: true})
	differential("origin_applied", CloudResourceSummaryFilter{
		GroupBy: "resource_type", ManagementOrigin: "applied", Limit: 50, AllScopes: true,
	})
	scopedGroups, scopedTotal := differential("scoped_repo_and_scope_grant", CloudResourceSummaryFilter{
		GroupBy: "resource_type", Limit: 50,
		AllowedRepositoryIDs: []string{"repository:infra-12438"}, AllowedScopeIDs: []string{scopeA},
	})
	if scopedTotal != 5 { // repo bucket + a bucket + ec2 + lambda + padded appsync; other excluded
		t.Fatalf("scoped differential = %v total %d, want 5", scopedGroups, scopedTotal)
	}
	outGroups, outTotal := differential("scoped_other_only", CloudResourceSummaryFilter{
		GroupBy: "resource_type", Limit: 50, AllowedScopeIDs: []string{scopeOther},
	})
	if outTotal != 1 || outGroups["aws_s3_bucket"] != 1 {
		t.Fatalf("out-of-grant differential = %v total %d, want only the granted other-scope bucket", outGroups, outTotal)
	}
	differential("scoped_empty_grant", CloudResourceSummaryFilter{GroupBy: "resource_type", Limit: 50})

	// Owning-repo batch differential on the candidate scan both paths feed.
	batchDifferential(t, ctx, db)

	// The store now serves the stamped path and still returns the same total.
	postMarker, err := store.SummarizeCloudResources(ctx, allScopes)
	if err != nil {
		t.Fatalf("SummarizeCloudResources after marker: %v", err)
	}
	if postMarker.Total != 6 {
		t.Fatalf("post-marker summary total = %d groups %+v, want 6 via stamped path", postMarker.Total, postMarker.Groups)
	}

	// PROBE-P3 regression: an unstamped winning row written after the marker
	// (old replica during rollout, or the graph seed) is counted by legacy
	// but not by stamped, then a later marker-present Run stamps it so the
	// stamped path counts it too.
	insertFact("f-post-marker", scopeA, "gen-a2", "aws_resource", false,
		map[string]any{"resource_type": "aws_lambda_function", "arn": "arn:aws:s3:::u-post-marker"})
	postMarkerRow, _ := json.Marshal(map[string]any{
		"uid": "u-post-marker", "resource_type": "aws_lambda_function", "collector_kind": "aws",
		"region": "us-east-1", "account_id": "111122223333",
		"arn": "arn:aws:s3:::u-post-marker", "source_fact_id": "f-post-marker",
		"management_origin": "observed",
	})
	if _, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ('u-post-marker', 'order:u-post-marker', $1::jsonb, now())`, string(postMarkerRow)); err != nil {
		t.Fatalf("insert post-marker owner: %v", err)
	}
	preRepairSQL, preRepairArgs := buildCloudResourceSummaryStampedQueryWithMatches(allScopes, cloudResourceFactMatches{})
	if _, preRepairTotal := runSummary(preRepairSQL, preRepairArgs); preRepairTotal != 6 {
		t.Fatalf("stamped total before post-marker repair = %d, want 6 (post-marker row still unstamped)", preRepairTotal)
	}
	repaired, err := backfiller.Run(ctx)
	if err != nil {
		t.Fatalf("post-marker stamp repair: %v", err)
	}
	if !repaired.AlreadyComplete || repaired.RowsStamped != 1 {
		t.Fatalf("post-marker repair = %+v, want already-complete with 1 row stamped", repaired)
	}
	if groups, total := differential("all_scopes_post_marker_repair", allScopes); total != 7 || groups["aws_lambda_function"] != 2 {
		t.Fatalf("post-marker differential = %v total %d, want lambda=2 total 7", groups, total)
	}
	repairedSummary, err := store.SummarizeCloudResources(ctx, allScopes)
	if err != nil {
		t.Fatalf("SummarizeCloudResources after post-marker repair: %v", err)
	}
	if repairedSummary.Total != 7 {
		t.Fatalf("stamped summary total after post-marker repair = %d groups %+v, want 7", repairedSummary.Total, repairedSummary.Groups)
	}

	assertLosingRetryCannotMoveStamps(t, ctx, db)

	// Producer parity on awkward input: the Go stamp writer trims the
	// scope and generation keys (strings.TrimSpace, matching the #12427
	// scope stamp), so the backfill SQL must write the same trimmed
	// stamps for the same winning fact. Seed a scope and generation
	// whose stored ids are whitespace-padded (the foreign keys still
	// resolve), let the backfill stamp the row, and require the stamps
	// to come back trimmed, exactly as StampOwnerLiveness writes them.
	const paddedScope, paddedGen = " aws:cloud:padded-scope ", "\tgen-padded "
	seedScope(paddedScope, "aws_cloud", "aws:padded", paddedGen, map[string]string{paddedGen: "active"})
	insertFact("f-padded-scope", paddedScope, paddedGen, "aws_resource", false,
		map[string]any{"resource_type": "aws_lambda_function", "arn": "arn:aws:s3:::u-padded-scope"})
	paddedRow, _ := json.Marshal(map[string]any{
		"uid": "u-padded-scope", "resource_type": "aws_lambda_function", "collector_kind": "aws",
		"region": "us-east-1", "account_id": "111122223333",
		"arn": "arn:aws:s3:::u-padded-scope", "source_fact_id": "f-padded-scope",
		"management_origin": "observed",
	})
	if _, err := db.ExecContext(ctx, `
INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ('u-padded-scope', 'order:u-padded-scope', $1::jsonb, now())`, string(paddedRow)); err != nil {
		t.Fatalf("insert padded-scope owner: %v", err)
	}
	paddedRepair, err := backfiller.Run(ctx)
	if err != nil {
		t.Fatalf("padded-scope stamp repair: %v", err)
	}
	if paddedRepair.RowsStamped != 1 {
		t.Fatalf("padded-scope repair stamped %d rows, want 1", paddedRepair.RowsStamped)
	}
	var paddedScopeStamp, paddedGenStamp string
	if err := db.QueryRowContext(ctx, `
SELECT winning_row->>'scope_id', winning_row->>'generation_id'
FROM graph_node_owner WHERE uid = 'u-padded-scope'`).Scan(&paddedScopeStamp, &paddedGenStamp); err != nil {
		t.Fatalf("read padded-scope stamps: %v", err)
	}
	if paddedScopeStamp != "aws:cloud:padded-scope" || paddedGenStamp != "gen-padded" {
		t.Fatalf("padded-scope stamps = %q/%q, want trimmed aws:cloud:padded-scope/gen-padded to match the Go stamp writer", paddedScopeStamp, paddedGenStamp)
	}
}

// assertLosingRetryCannotMoveStamps proves the stamps persist atomically
// through the existing order-key owner upsert: a losing retry (lower order
// key, different stamped scope/generation) cannot move the winner's stamped
// keys in winning_row.
func assertLosingRetryCannotMoveStamps(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	store := ownerstore.NewGraphNodeOwnerStore()
	database := storagepostgres.SQLDB{DB: db}
	stampedEntry := func(orderKey, scopeID, generationID string) ownerstore.GraphNodeOwnerEntry {
		raw, _ := json.Marshal(map[string]any{
			"uid": "u-stamp-race", "resource_type": "aws_s3_bucket", "source_fact_id": "fact-" + orderKey,
			"scope_id": scopeID, "generation_id": generationID,
			"source_is_tombstone": false, "source_payload_appsync_key": false,
		})
		return ownerstore.GraphNodeOwnerEntry{UID: "u-stamp-race", SourceOrderKey: orderKey, WinningRow: raw}
	}
	resolve := func(entry ownerstore.GraphNodeOwnerEntry) (map[string]struct{}, int) {
		t.Helper()
		tx, err := database.Begin(ctx)
		if err != nil {
			t.Fatalf("begin owner tx: %v", err)
		}
		owned, lost, err := store.ResolveOwnedUIDs(ctx, tx, []ownerstore.GraphNodeOwnerEntry{entry}, time.Now().UTC())
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("resolve owned uids: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit owner tx: %v", err)
		}
		return owned, lost
	}
	if owned, _ := resolve(stampedEntry("2000-winner", "scope-winner", "gen-winner")); len(owned) != 1 {
		t.Fatalf("winner owned = %v, want the uid", owned)
	}
	if owned, lost := resolve(stampedEntry("1000-loser", "scope-loser", "gen-loser")); len(owned) != 0 || lost != 1 {
		t.Fatalf("loser owned = %v lost = %d, want none owned and 1 lost", owned, lost)
	}
	var rawRow []byte
	if err := db.QueryRowContext(ctx, "SELECT winning_row FROM graph_node_owner WHERE uid = 'u-stamp-race'").Scan(&rawRow); err != nil {
		t.Fatalf("read stamp race row: %v", err)
	}
	var row map[string]any
	if err := json.Unmarshal(rawRow, &row); err != nil {
		t.Fatalf("winning_row not JSON: %v", err)
	}
	if row["scope_id"] != "scope-winner" || row["generation_id"] != "gen-winner" || row["source_fact_id"] != "fact-2000-winner" {
		t.Fatalf("stamped keys moved by losing retry: %v", row)
	}
}

// runCloudResourceStampBackfillForLiveTest runs the production #12438 stamp
// backfill over a live test's seeded owner rows so its summary assertions
// exercise the stamped query path (the post-marker production default)
// rather than silently staying on the legacy fallback.
func runCloudResourceStampBackfillForLiveTest(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	backfiller := ownerstore.CloudResourceStampBackfiller{DB: storagepostgres.SQLDB{DB: db}}
	if _, err := backfiller.Run(ctx); err != nil {
		t.Fatalf("run stamp backfill for live test: %v", err)
	}
}

// batchDifferential compares legacy and stamped owning-repo candidate batch
// outputs (uid sets) for an all-scopes scan and a scoped scan.
func batchDifferential(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	collect := func(sqlText string, args []any) map[string]bool {
		t.Helper()
		rows, err := db.QueryContext(ctx, sqlText, args...)
		if err != nil {
			t.Fatalf("run batch: %v\n%s", err, sqlText)
		}
		defer func() { _ = rows.Close() }()
		uids := map[string]bool{}
		for rows.Next() {
			var uid, resType, origin, group string
			if err := rows.Scan(&uid, &resType, &origin, &group); err != nil {
				t.Fatalf("scan batch row: %v", err)
			}
			uids[uid] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate batch rows: %v", err)
		}
		return uids
	}
	for _, tc := range []struct {
		name   string
		filter CloudResourceSummaryFilter
	}{
		{"batch_all_scopes", CloudResourceSummaryFilter{GroupBy: "resource_type", OwningRepoID: "repository:infra-12438", AllScopes: true}},
		{"batch_scoped", CloudResourceSummaryFilter{
			GroupBy: "resource_type", OwningRepoID: "repository:infra-12438",
			AllowedRepositoryIDs: []string{"repository:infra-12438"}, AllowedScopeIDs: []string{"aws:cloud:111122223333:us-east-1:s3"},
		}},
	} {
		legacySQL, legacyArgs := buildCloudResourceOwningRepoSummaryBatchQuery(tc.filter, cloudResourceFactMatches{}, "", "", 500)
		if !strings.Contains(legacySQL, "fact.fact_id = owner.winning_row->>'source_fact_id'") {
			t.Fatalf("%s: legacy batch builder drifted:\n%s", tc.name, legacySQL)
		}
		stampedSQL, stampedArgs := buildCloudResourceOwningRepoSummaryStampedBatchQuery(tc.filter, cloudResourceFactMatches{}, "", "", 500)
		legacyUIDs, stampedUIDs := collect(legacySQL, legacyArgs), collect(stampedSQL, stampedArgs)
		if !reflect.DeepEqual(legacyUIDs, stampedUIDs) {
			t.Fatalf("%s: legacy uids %v, stamped uids %v", tc.name, legacyUIDs, stampedUIDs)
		}
	}
}
