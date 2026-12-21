// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// driftHandlerProbes drives the runtime and config-state drift family
// (aws_runtime_drift.findings.list, cloud_runtime_drift.readback.list,
// terraform_config_state_drift.findings.list) through the production-wired
// IaC, cloud drift, and Terraform drift handlers (#11212).
//
// The AWS route reuses the IaC management store and needs a valid 12-digit
// account_id (or aws: scope_id); the cloud route also serves the drift
// investigation packet under the same capability, so both routes are driven;
// the Terraform route needs a state_snapshot: scope_id.
func driftHandlerProbes() []handlerProbe {
	post := func(capability, variant, target, body string, build func(*audit.Recorder, *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, body)
		}}
	}
	get := func(capability, variant, target string, build func(*audit.Recorder, *audit.GraphRecorder) mounter) handlerProbe {
		return handlerProbe{capability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, build(sql, graph), target, "")
		}}
	}
	iacMount := func(sql *audit.Recorder, graph *audit.GraphRecorder) mounter { return wiredIaCHandler(sql, graph) }
	cloudMount := func(sql *audit.Recorder, _ *audit.GraphRecorder) mounter { return wiredCloudRuntimeDriftHandler(sql) }
	terraformMount := func(sql *audit.Recorder, _ *audit.GraphRecorder) mounter { return wiredTerraformDriftHandler(sql) }
	const (
		aws       = "aws_runtime_drift.findings.list"
		cloud     = "cloud_runtime_drift.readback.list"
		terraform = "terraform_config_state_drift.findings.list"
	)
	return []handlerProbe{
		post(aws, "account", "/api/v0/aws/runtime-drift/findings",
			`{"account_id":"`+probeAccount+`","limit":10}`, iacMount),
		post(aws, "scope, arn and kinds, later page", "/api/v0/aws/runtime-drift/findings",
			`{"scope_id":"aws:`+probeAccount+`:us-east-1:ec2","arn":"`+probeARN+`",`+
				`"finding_kinds":["unmanaged_cloud_resource"],"limit":10,"offset":5}`, iacMount),
		post(cloud, "scope", "/api/v0/cloud/runtime-drift/findings",
			`{"scope_id":"scope:a","limit":10}`, cloudMount),
		post(cloud, "provider, resource and kinds, later page", "/api/v0/cloud/runtime-drift/findings",
			`{"scope_id":"scope:a","provider":"gcp","cloud_resource_uid":"cloud:uid",`+
				`"finding_kinds":["orphaned_cloud_resource"],"limit":10,"offset":5}`, cloudMount),
		get(cloud, "drift packet by scope",
			"/api/v0/investigations/drift/packet?scope_id=scope:a&limit=10", cloudMount),
		get(cloud, "drift packet by provider, later page",
			"/api/v0/investigations/drift/packet?scope_id=scope:a&provider=aws&cloud_resource_uid=cloud:uid&limit=10&offset=5", cloudMount),
		post(terraform, "scope anchored", "/api/v0/terraform/config-state-drift/findings",
			`{"scope_id":"state_snapshot:s1","limit":10}`, terraformMount),
		post(terraform, "address, outcome and kinds, later page", "/api/v0/terraform/config-state-drift/findings",
			`{"scope_id":"state_snapshot:s1","address":"aws_s3_bucket.b","outcome":"exact",`+
				`"drift_kinds":["added_in_state"],"limit":10,"offset":5}`, terraformMount),
	}
}

// TestDriftHandlerProbesCatchUndeclaredRead is the seeded RED/GREEN pair for
// the drift family (#11212). RED: each capability fails a planted declaration
// missing fact_records_reducer. GREEN: the matrix declarations pass the family
// probes as measured.
func TestDriftHandlerProbesCatchUndeclaredRead(t *testing.T) {
	declared := declaredStores(t)
	probes := driftHandlerProbes()
	measured := measureProbes(probes)
	capabilities := []string{
		"aws_runtime_drift.findings.list",
		"cloud_runtime_drift.readback.list",
		"terraform_config_state_drift.findings.list",
	}
	for _, capability := range capabilities {
		planted := map[string][]string{}
		for capID, stores := range declared {
			planted[capID] = stores
		}
		planted[capability] = withoutStore(declared[capability], audit.StoreFactRecordsReducer)
		if !slices.ContainsFunc(problemsNaming(handlerProbeProblemsOf(planted, map[string]bool{}, probes, measured), capability), func(p string) bool {
			return strings.Contains(p, audit.StoreFactRecordsReducer)
		}) {
			t.Errorf("RED: %s without %s passes its probes", capability, audit.StoreFactRecordsReducer)
		}
	}
	green := handlerProbeProblemsOf(declared, noStoreCapabilities(), probes, measured)
	for _, capability := range capabilities {
		for _, problem := range problemsNaming(green, capability) {
			t.Errorf("GREEN: %s", problem)
		}
	}
}
