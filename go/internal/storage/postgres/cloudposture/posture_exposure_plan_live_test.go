// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// TestPostureExposureReconcileLiveIndexPlans proves the exposure-reconcile key
// read and UPDATE stay on the account_id-leading index instead of scanning the
// whole posture table, under both the bound and the generic prepared plan.
func TestPostureExposureReconcileLiveIndexPlans(t *testing.T) {
	ctx, database := openCloudPostureProofDB(t)
	store := cloudposture.NewPostureStore(postgres.SQLDB{DB: database})
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	const scopeID = "aws:cloudposture:exposure-plan-seed"
	seedCloudPostureScope(ctx, t, database, scopeID, "gen-1", "gen-1", now)

	const totalRows = 5000
	rows := make([]cloudposture.PostureRow, 0, totalRows)
	regions := []string{"us-east-1", "us-west-2", "eu-west-1"}
	for i := 0; i < totalRows; i++ {
		rows = append(rows, cloudposture.PostureRow{
			Provider: "aws", SourceService: "inspector2",
			AccountID: fmt.Sprintf("10000000%04d", i%500), Region: regions[i%len(regions)],
			ResourceType: "aws_ec2_instance", ResourceID: fmt.Sprintf("i-%017x", i),
			ScanStatus: "ACTIVE", FencingToken: 1, ObservedAt: now,
		})
	}
	if _, err := store.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true,
		FencingToken: 1, HasFencingToken: true, PruneWatermark: now, Rows: rows,
	}); err != nil {
		t.Fatalf("seed postures: %v", err)
	}
	mustExecCloudPostureSQL(ctx, t, database, "analyze posture", "ANALYZE cloud_vulnerability_posture_current")

	const table = "cloud_vulnerability_posture_current"
	const index = "cloud_vulnerability_posture_current_account_browse_idx"
	acct, region := "100000000042", "us-east-1"

	selectArgs := []any{acct, region}
	plan := explainCloudPostureJSON(ctx, t, database, "exposure_keys[default]", cloudposture.SelectPostureExposureKeysSQLForTest, selectArgs...)
	assertCloudPostureUsesIndex(t, "exposure_keys[default]", plan, index)
	assertCloudPostureNoSeqScan(t, "exposure_keys[default]", table, plan)
	plan = explainCloudPostureGenericJSON(ctx, t, database, "cp_exposure_keys", "exposure_keys[force_generic_plan]", cloudposture.SelectPostureExposureKeysSQLForTest, selectArgs)
	assertCloudPostureUsesIndex(t, "exposure_keys[force_generic_plan]", plan, index)
	assertCloudPostureNoSeqScan(t, "exposure_keys[force_generic_plan]", table, plan)

	// EXPLAIN ANALYZE executes the UPDATE; this is a disposable clone.
	updateArgs := []any{
		acct, region,
		array.StringArray([]string{"aws_ec2_instance"}), array.StringArray([]string{fmt.Sprintf("i-%017x", 42)}),
		array.StringArray([]string{""}), array.StringArray([]string{"PUBLIC-DIRECT+REACHABLE"}),
		array.StringArray([]string{"[22,443]"}),
	}
	plan = explainCloudPostureJSON(ctx, t, database, "exposure_update[default]", cloudposture.UpdatePostureExposureSQLForTest, updateArgs...)
	assertCloudPostureUsesIndex(t, "exposure_update[default]", plan, index, "cloud_vulnerability_posture_current_pkey")
	assertCloudPostureNoSeqScan(t, "exposure_update[default]", table, plan)
	plan = explainCloudPostureGenericPlan(ctx, t, database, false, "cp_exposure_update", "exposure_update[force_generic_plan]", cloudposture.UpdatePostureExposureSQLForTest, updateArgs)
	assertCloudPostureUsesIndex(t, "exposure_update[force_generic_plan]", plan, index, "cloud_vulnerability_posture_current_pkey")
	assertCloudPostureNoSeqScan(t, "exposure_update[force_generic_plan]", table, plan)
}
