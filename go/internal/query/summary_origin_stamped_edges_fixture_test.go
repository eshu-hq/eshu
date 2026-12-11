// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"testing"
)

// This file extends TestCloudResourceOriginStampedDifferentialLive for
// #12517: the stamped group path now tallies owners per stamp and checks
// liveness once per (scope_id, generation_id), so the differential needs dead
// stamps, source verdicts, every group key, the optional owner filters, and
// owners the origin filters select.

// seedOriginStampedEdgeOwners adds owners that only differ from the base
// fixture in liveness, source verdicts, or group and filter columns. Each
// owner's stamps and verdicts agree with its source fact, as the production
// row builders write them.
func seedOriginStampedEdgeOwners(
	t *testing.T,
	exec func(query string, args ...any),
	insertFact func(id, scopeID, gen, kind string, tombstone bool, payload map[string]any),
	scopeCloud, scopeOther string,
) {
	t.Helper()
	owner := func(uid, scopeID, gen string, tombstone bool, extra, factExtra map[string]any) {
		t.Helper()
		row := map[string]any{
			"uid": uid, "resource_type": "aws_s3_bucket", "collector_kind": "aws",
			"region": "us-east-1", "account_id": "111122223333",
			"arn": "arn:aws:s3:::" + uid, "source_fact_id": "src-" + uid,
			"management_origin": "observed", "scope_id": scopeID, "generation_id": gen,
			"source_is_tombstone": tombstone, "source_payload_appsync_key": false,
		}
		for k, v := range extra {
			row[k] = v
		}
		payload := map[string]any{"resource_type": row["resource_type"], "arn": row["arn"]}
		for k, v := range factExtra {
			payload[k] = v
		}
		rowJSON, err := json.Marshal(row)
		if err != nil {
			t.Fatalf("marshal %s: %v", uid, err)
		}
		exec(`INSERT INTO graph_node_owner (uid, source_order_key, winning_row, updated_at)
VALUES ($1, 'order:' || $1, $2::jsonb, now())`, uid, string(rowJSON))
		insertFact("src-"+uid, scopeID, gen, "aws_resource", tombstone, payload)
	}
	// Dead stamps: superseded stays dead; pending goes live when the test
	// later promotes gen-other-2.
	owner("u-dead-superseded", scopeCloud, "gen-cloud-old", false, nil, nil)
	owner("u-pending", scopeOther, "gen-other-2", false, nil, nil)
	owner("u-tombstoned-source", scopeCloud, "gen-cloud", true, nil, nil)
	owner("u-appsync-source", scopeCloud, "gen-cloud", false,
		map[string]any{"source_payload_appsync_key": true},
		map[string]any{"data_type": "aws_appsync_api_key"})
	owner("u-appsync-type", scopeCloud, "gen-cloud", false,
		map[string]any{"resource_type": "aws_appsync_api_key"}, nil)
	owner("u-gcp-live", scopeCloud, "gen-cloud", false, map[string]any{
		"resource_type": "gcp_compute_instance", "collector_kind": "gcp",
		"region": "europe-west1", "account_id": "proj-12517",
		"service_kind": "compute", "state": "running",
	}, nil)
	// No origin of its own and no evidence: the only owner whose effective
	// origin is unknown.
	owner("u-unknown-live", scopeCloud, "gen-cloud", false, map[string]any{"management_origin": ""}, nil)
	// An applied identity for the dead owner: a path that lost the liveness
	// check would count it as applied.
	insertFact("id-dead", scopeCloud, "gen-cloud", "reducer_cloud_resource_identity", false,
		map[string]any{"cloud_resource_uid": "u-dead-superseded", "management_origin": "applied"})
}

// assertOriginStampedGroupShapes runs the legacy-vs-stamped differential over
// every group key and optional owner filter that reaches the origin group
// path, for each caller grant shape.
func assertOriginStampedGroupShapes(
	t *testing.T,
	differential func(name string, filter CloudResourceSummaryFilter) (map[string]int64, int64),
	grantShapes map[string]CloudResourceSummaryFilter,
) {
	t.Helper()
	narrow := map[string]func(*CloudResourceSummaryFilter){
		"none":          func(*CloudResourceSummaryFilter) {},
		"provider":      func(f *CloudResourceSummaryFilter) { f.Provider = "gcp" },
		"resource_type": func(f *CloudResourceSummaryFilter) { f.ResourceType = "gcp_compute_instance" },
		"region":        func(f *CloudResourceSummaryFilter) { f.Region = "europe-west1" },
		"account":       func(f *CloudResourceSummaryFilter) { f.AccountID = "proj-12517" },
		"service_kind":  func(f *CloudResourceSummaryFilter) { f.ServiceKind = "compute" },
		"state":         func(f *CloudResourceSummaryFilter) { f.State = "running" },
		"query":         func(f *CloudResourceSummaryFilter) { f.Query = "u-gcp" },
	}
	for shape, grant := range grantShapes {
		for _, groupBy := range []string{"provider", "account_id", "region", "management_origin"} {
			f := grant
			f.GroupBy = groupBy
			f.ManagementOrigin = "observed"
			differential(shape+"/observed_by_"+groupBy, f)
		}
		for name, apply := range narrow {
			f := grant
			f.GroupBy = "management_origin"
			apply(&f)
			differential(shape+"/origin_group_filter_"+name, f)
		}
	}
	// The filters must select rows, or the differential above proves nothing.
	for name, apply := range narrow {
		f := grantShapes["all_scopes"]
		f.GroupBy = "management_origin"
		apply(&f)
		if _, total := differential("selects/"+name, f); total == 0 {
			t.Fatalf("filter %s selected no owners; the differential is vacuous", name)
		}
	}
	// So must the origin filters: a stamped builder that matched nothing
	// would otherwise agree with an empty legacy result.
	for _, origin := range []string{"observed", "unknown"} {
		f := grantShapes["all_scopes"]
		f.GroupBy = "resource_type"
		f.ManagementOrigin = origin
		if _, total := differential("selects/origin_"+origin, f); total == 0 {
			t.Fatalf("origin filter %s selected no owners; the differential is vacuous", origin)
		}
	}
}
