// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/iac"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// iacProbes drives the AWS runtime drift management store. Eight capabilities
// answer from the same Count and List pair (the AWS drift list, the IaC
// management status, explanation and unmanaged-resource reads, the Terraform
// import plan, and the replatforming ownership, plan and rollup reads); the
// selector inventory reads the active scope inventory instead. Each capability
// is probed on the store call its handler makes, in its own variants: the
// filter anchors (scope, account prefix, ARN, kinds) and the scoped grant are
// the branches the statement builder takes.
func iacProbes() []probe {
	managementRun := func(filter iac.ManagementFilter) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			store := iac.NewPostgresIaCManagementStoreWithReadStore(recorder)
			_, _ = store.CountUnmanagedCloudResources(ctx, filter)
			_, _ = store.ListUnmanagedCloudResources(ctx, filter)
		}
	}
	kinds := []string{"orphaned_cloud_resource", "unmanaged_cloud_resource"}
	variants := []struct {
		name   string
		filter iac.ManagementFilter
	}{
		{"scope anchored", iac.ManagementFilter{ScopeID: "aws:123456789012:us-east-1:ec2", Limit: 10}},
		{"account and region prefix", iac.ManagementFilter{AccountID: "123456789012", Region: "us-east-1", Limit: 10}},
		{"exact arn and finding kinds", iac.ManagementFilter{
			ScopeID: "aws:123456789012:us-east-1:ec2", ARN: "arn:aws:ec2:us-east-1:123456789012:instance/i-1", FindingKinds: kinds, Limit: 1,
		}},
		{"scoped grant", iac.ManagementFilter{
			AccountID: "123456789012", FindingKinds: kinds, Limit: 10, Scoped: true, AllowedScopeIDs: []string{"aws:123456789012:us-east-1:ec2"},
		}},
	}
	capabilities := []string{
		"aws_runtime_drift.findings.list",
		"iac_management.explain_status",
		"iac_management.find_unmanaged_resources",
		"iac_management.get_status",
		"iac_management.propose_terraform_import_plan",
		"replatforming.ownership.candidates",
		"replatforming.plan.readiness",
		"replatforming.rollups.readiness",
	}
	var out []probe
	for _, capability := range capabilities {
		for _, variant := range variants {
			out = append(out, probe{capability, variant.name, managementRun(variant.filter)})
		}
	}
	selector := func(allowed []string) func(context.Context, *audit.Recorder) {
		return func(ctx context.Context, recorder *audit.Recorder) {
			_, _ = iac.NewPostgresIaCManagementStoreWithReadStore(recorder).ListReplatformingSelectors(ctx, 10, allowed)
		}
	}
	return append(out,
		probe{"replatforming.selector_inventory", "ungranted", selector(nil)},
		probe{"replatforming.selector_inventory", "scope grant", selector([]string{"aws:123456789012:us-east-1:ec2"})},
	)
}
