// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/query/terraform/drift"
)

// cloudProbes drives the cloud and Terraform drift read models.
//
// cloud_inventory.readback.list stays waived: its statement selects
// jsonb_build_object('fact_kind', fact_records.fact_kind, ...), which the
// classifier refuses (fact_kind as a function argument), so a probe fails closed
// on a statement whose kind is in fact the literal in its WHERE clause. The
// classifier belongs to another lane.
func cloudProbes() []probe {
	const cloudDrift = "cloud_runtime_drift.readback.list"
	const terraformDrift = "terraform_config_state_drift.findings.list"
	driftFilter := func(mutate func(*query.MultiCloudRuntimeDriftFilter)) query.MultiCloudRuntimeDriftFilter {
		filter := query.MultiCloudRuntimeDriftFilter{ScopeID: "scope:a", Limit: 10}
		if mutate != nil {
			mutate(&filter)
		}
		return filter
	}
	cloudDriftRun := func(mutate func(*query.MultiCloudRuntimeDriftFilter)) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			store := query.NewPostgresMultiCloudRuntimeDriftStoreWithReadStore(recorder)
			_, _ = store.ListActiveMultiCloudRuntimeDriftFindings(ctx, driftFilter(mutate))
			_, _ = store.CountActiveMultiCloudRuntimeDriftFindings(ctx, driftFilter(mutate))
		}
	}
	terraformRun := func(filter drift.FindingFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			store := drift.NewPostgresFindingStoreWithReadStore(recorder)
			_, _ = store.ListActiveFindings(ctx, filter)
			_, _ = store.CountActiveFindings(ctx, filter)
		}
	}
	return []probe{
		{cloudDrift, "all providers", cloudDriftRun(nil)},
		{cloudDrift, "aws", cloudDriftRun(func(f *query.MultiCloudRuntimeDriftFilter) { f.Provider = "aws" })},
		{cloudDrift, "gcp, one resource, finding kinds", cloudDriftRun(func(f *query.MultiCloudRuntimeDriftFilter) {
			f.Provider, f.CloudResourceUID, f.FindingKinds = "gcp", "cloud:uid", []string{"orphaned_cloud_resource"}
		})},
		{terraformDrift, "scope anchored", terraformRun(drift.FindingFilter{ScopeID: "state_snapshot:s1", Limit: 10})},
		{terraformDrift, "scope anchored, granted, address and outcome", terraformRun(drift.FindingFilter{
			ScopeID: "state_snapshot:s1", Address: "aws_s3_bucket.b", Outcome: "exact", DriftKinds: []string{"added_in_state"},
			Limit: 10, Scoped: true, AllowedScopeIDs: []string{"state_snapshot:s1"},
		})},
	}
}
