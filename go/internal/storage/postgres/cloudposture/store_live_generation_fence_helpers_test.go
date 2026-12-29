// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// Cross-generation fencing live proof (#13556 Finding F1) for all five
// cloudposture current-state tables. Invoked only from the already-enrolled
// TestCloudPostureStoresLiveRoundTripReplayAndFencing so scheduled CI runs
// every assertion. Active generation stays unset for every gf scope, so the
// SQL generation-aware fences — not the superseded-write skip — decide.

type cpGFWriteFunc func(gen string, token int64, obs time.Time, complete bool, keys ...string) (cloudposture.WriteResult, error)

func cpGFRead(ctx context.Context, t *testing.T, db *sql.DB, table, scope, keyCol, key string) (string, int64, bool) {
	t.Helper()
	var gen string
	var tok int64
	// table and keyCol are compile-time constants from the table below.
	query := fmt.Sprintf("SELECT generation_id, fencing_token FROM %s WHERE scope_id = $1 AND %s = $2", table, keyCol)
	err := db.QueryRowContext(ctx, query, scope, key).Scan(&gen, &tok)
	if err == sql.ErrNoRows {
		return "", 0, false
	}
	if err != nil {
		t.Fatalf("gf read %s/%s: %v", table, key, err)
	}
	return gen, tok, true
}

// runCPGenerationFenceTable drives one table through: gen-1/token2/t1 seed,
// gen-2/token1/t2 overwrite + complete prune, late gen-1/token3/t1 retry
// that can neither overwrite nor prune, and gen-2/token2 at t2-1s skew win.
func runCPGenerationFenceTable(
	ctx context.Context, t *testing.T, db *sql.DB,
	name, table, keyCol, scope, gen1, gen2, keepKey, dropKey, guardKey string,
	write cpGFWriteFunc,
) {
	t.Helper()
	t1 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Minute)
	seedCloudPostureScope(ctx, t, db, scope, gen1, "", t1)
	seedCloudPostureScope(ctx, t, db, scope, gen2, "", t2)
	must := func(gen string, token int64, obs time.Time, complete bool, keys ...string) cloudposture.WriteResult {
		t.Helper()
		res, err := write(gen, token, obs, complete, keys...)
		if err != nil {
			t.Fatalf("gf %s write(%s): %v", name, gen, err)
		}
		return res
	}

	if res := must(gen1, 2, t1, false, keepKey, dropKey); res.Upserted != 2 {
		t.Fatalf("gf %s gen-1 seed = %+v, want 2 upserted", name, res)
	}
	// The guard row is gen-2-only and absent from the late retry below, so
	// a wrong late prune would visibly delete it.
	res := must(gen2, 1, t2, true, keepKey, guardKey)
	if res.Superseded || res.Upserted != 2 || res.Pruned != 1 || res.PruneStatus != cloudposture.PruneStatusApplied {
		t.Fatalf("gf %s gen-2 complete = %+v, want upserted=2 pruned=1 applied", name, res)
	}
	if gen, tok, ok := cpGFRead(ctx, t, db, table, scope, keyCol, keepKey); !ok || gen != gen2 || tok != 1 {
		t.Fatalf("gf %s keep after gen-2 = gen=%q tok=%d ok=%v, want %s/1", name, gen, tok, ok, gen2)
	}
	if _, _, ok := cpGFRead(ctx, t, db, table, scope, keyCol, dropKey); ok {
		t.Fatalf("gf %s drop row survived gen-2 prune", name)
	}

	res = must(gen1, 3, t1, true, keepKey)
	if res.Superseded || res.Upserted != 0 || res.StaleSkipped != 1 || res.Pruned != 0 {
		t.Fatalf("gf %s late gen-1 retry = %+v, want stale=1 pruned=0 not superseded", name, res)
	}
	if gen, tok, ok := cpGFRead(ctx, t, db, table, scope, keyCol, keepKey); !ok || gen != gen2 || tok != 1 {
		t.Fatalf("gf %s keep after late retry = gen=%q tok=%d ok=%v, want %s/1", name, gen, tok, ok, gen2)
	}
	if _, _, ok := cpGFRead(ctx, t, db, table, scope, keyCol, guardKey); !ok {
		t.Fatalf("gf %s late retry pruned guard row", name)
	}

	if res := must(gen2, 2, t2.Add(-time.Second), false, keepKey); res.Upserted != 1 {
		t.Fatalf("gf %s same-gen skew = %+v, want 1 upserted", name, res)
	}
	if gen, tok, ok := cpGFRead(ctx, t, db, table, scope, keyCol, keepKey); !ok || gen != gen2 || tok != 2 {
		t.Fatalf("gf %s keep after skew = gen=%q tok=%d ok=%v, want %s/2", name, gen, tok, ok, gen2)
	}
}

func runCloudPostureGenerationFenceLive(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	sqlDB := postgres.SQLDB{DB: db}
	postureStore := cloudposture.NewPostureStore(sqlDB)
	findingStore := cloudposture.NewFindingStore(sqlDB)
	taStore := cloudposture.NewTrustedAdvisorStore(sqlDB)
	acctStore := cloudposture.NewAccountMetadataStore(sqlDB)

	t.Run("cloud_vulnerability_posture_current", func(t *testing.T) {
		const scope = "aws:cloudposture:gf-posture:us-east-1"
		runCPGenerationFenceTable(ctx, t, db, "posture",
			"cloud_vulnerability_posture_current", "resource_id", scope,
			"gf-posture-1", "gf-posture-2", "i-gf-keep", "i-gf-drop", "i-gf-guard",
			func(gen string, token int64, obs time.Time, complete bool, keys ...string) (cloudposture.WriteResult, error) {
				rows := make([]cloudposture.PostureRow, 0, len(keys))
				for _, k := range keys {
					rows = append(rows, cloudposture.PostureRow{
						Provider: "aws", SourceService: "inspector2", AccountID: "777777777777", Region: "us-east-1",
						ResourceType: "aws_ec2_instance", ResourceID: k, ScanStatus: "ACTIVE",
						CriticalCount: token, TotalFindingsCount: token, FencingToken: token, ObservedAt: obs,
					})
				}
				return postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
					ScopeID: scope, GenerationID: gen, Complete: complete,
					FencingToken: token, HasFencingToken: true, PruneWatermark: obs, Rows: rows,
				})
			})
	})

	t.Run("cloud_vulnerability_findings", func(t *testing.T) {
		const scope = "aws:cloudposture:gf-findings:us-east-1"
		runCPGenerationFenceTable(ctx, t, db, "findings",
			"cloud_vulnerability_findings", "dedup_key", scope,
			"gf-findings-1", "gf-findings-2", "gf:f-keep", "gf:f-drop", "gf:f-guard",
			func(gen string, token int64, obs time.Time, complete bool, keys ...string) (cloudposture.WriteResult, error) {
				rows := make([]cloudposture.FindingRow, 0, len(keys))
				for _, k := range keys {
					rows = append(rows, cloudposture.FindingRow{
						Provider: "aws", SourceService: "inspector2", DedupKey: k,
						FindingID: k, FindingType: "PACKAGE_VULNERABILITY", Title: "gf-" + k,
						AccountID: "777777777777", Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "i-0001",
						CVEID: "CVE-2026-9001", PackageName: "openssl", SeverityLabel: "CRITICAL",
						RecordState: "ACTIVE", FencingToken: token, ObservedAt: obs,
					})
				}
				return findingStore.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
					ScopeID: scope, GenerationID: gen, Complete: complete,
					FencingToken: token, HasFencingToken: true, PruneWatermark: obs, Rows: rows,
				})
			})
	})

	t.Run("cloud_trusted_advisor_checks_current", func(t *testing.T) {
		const scope = "aws:cloudposture:gf-ta-checks:us-east-1"
		runCPGenerationFenceTable(ctx, t, db, "ta checks",
			"cloud_trusted_advisor_checks_current", "dedup_key", scope,
			"gf-tac-1", "gf-tac-2", "gf:chk-keep", "gf:chk-drop", "gf:chk-guard",
			func(gen string, token int64, obs time.Time, complete bool, keys ...string) (cloudposture.WriteResult, error) {
				rows := make([]cloudposture.TrustedAdvisorCheckRow, 0, len(keys))
				for _, k := range keys {
					rows = append(rows, cloudposture.TrustedAdvisorCheckRow{
						Provider: "aws", DedupKey: k, AccountID: "777777777777", CheckID: k,
						Name: "gf-" + k, Status: "ERROR", Source: "ta_check", AWSService: "s3",
						FencingToken: token, ObservedAt: obs,
					})
				}
				return taStore.ReplaceChecksScopeGeneration(ctx, cloudposture.TrustedAdvisorCheckGenerationWrite{
					ScopeID: scope, GenerationID: gen, Complete: complete,
					FencingToken: token, HasFencingToken: true, PruneWatermark: obs, Rows: rows,
				})
			})
	})

	t.Run("cloud_trusted_advisor_resources_current", func(t *testing.T) {
		const scope = "aws:cloudposture:gf-ta-resources:us-east-1"
		runCPGenerationFenceTable(ctx, t, db, "ta resources",
			"cloud_trusted_advisor_resources_current", "dedup_key", scope,
			"gf-tar-1", "gf-tar-2", "gf:res-keep", "gf:res-drop", "gf:res-guard",
			func(gen string, token int64, obs time.Time, complete bool, keys ...string) (cloudposture.WriteResult, error) {
				rows := make([]cloudposture.TrustedAdvisorResourceRow, 0, len(keys))
				for _, k := range keys {
					rows = append(rows, cloudposture.TrustedAdvisorResourceRow{
						Provider: "aws", DedupKey: k, AccountID: "777777777777", CheckID: "chk-gf",
						ResourceID: k, TargetResourceID: k, Status: "ERROR", Source: "ta_check", AWSService: "s3",
						FencingToken: token, ObservedAt: obs,
					})
				}
				return taStore.ReplaceResourcesScopeGeneration(ctx, cloudposture.TrustedAdvisorResourceGenerationWrite{
					ScopeID: scope, GenerationID: gen, Complete: complete,
					FencingToken: token, HasFencingToken: true, PruneWatermark: obs, Rows: rows,
				})
			})
	})

	t.Run("cloud_account_metadata_current", func(t *testing.T) {
		const scope = "aws:cloudposture:gf-account:us-east-1"
		runCPGenerationFenceTable(ctx, t, db, "account",
			"cloud_account_metadata_current", "account_id", scope,
			"gf-acct-1", "gf-acct-2", "700000000001", "700000000002", "700000000003",
			func(gen string, token int64, obs time.Time, complete bool, keys ...string) (cloudposture.WriteResult, error) {
				rows := make([]cloudposture.AccountMetadataRow, 0, len(keys))
				for _, k := range keys {
					rows = append(rows, cloudposture.AccountMetadataRow{
						Provider: "aws", AccountID: k, Alias: "gf-acct-" + k, Status: "ACTIVE",
						FencingToken: token, ObservedAt: obs,
					})
				}
				return acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
					ScopeID: scope, GenerationID: gen, Complete: complete,
					FencingToken: token, HasFencingToken: true, PruneWatermark: obs, Rows: rows,
				})
			})
	})
}
