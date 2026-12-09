// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestNormalizeDNSName(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"API.Payments.EXAMPLE.com.": "api.payments.example.com",
		"  web.internal. ":          "web.internal",
		"":                          "",
	}
	for in, want := range cases {
		if got := NormalizeDNSName(in); got != want {
			t.Errorf("NormalizeDNSName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildProvenanceFromRowsFailClosedAndScopedRedaction(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{
		{"role": "provisioning", "resolution_path": "applied_as_matches_state", "repo_id": "repo-iac-1", "repo_name": "iac-one", "state_uid": "tsr:1"},
		{"role": "provisioning", "resolution_path": "applied_as_tracks_state", "repo_id": "repo-iac-2", "repo_name": "iac-two", "backend_uid": "tfb:2"},
		{"role": "build", "resolution_path": "workload_instance_runs_image_built_from", "repo_id": "repo-app", "repo_name": "app", "instance_id": "wi:foreign", "instance_repo_id": "repo-foreign", "image_uid": "img:1"},
		{"role": "consuming_workload", "resolution_path": "uses_workload_instance", "repo_id": "repo-iac-1", "workload_id": "wl:1", "workload_name": "api", "instance_id": "wi:1", "instance_env": "prod"},
		{"role": "consuming_workload", "resolution_path": "uses_workload_instance", "repo_id": "repo-foreign", "workload_id": "wl:2", "workload_name": "foreign", "instance_id": "wi:foreign", "instance_env": "prod"},
	}

	unscoped := BuildProvenanceFromRows(rows, querycontract.RepositoryAccessFilter{AllScopes: true}, nil, 50)
	if got := querycontract.StringVal(unscoped.ProvisioningRepo, "status"); got != "ambiguous" {
		t.Fatalf("unscoped provisioning status = %q, want ambiguous", got)
	}
	if got := querycontract.StringVal(unscoped.ProvisioningRepo, "repo_id"); got != "" {
		t.Fatalf("ambiguous provisioning must fail closed and omit repo_id, got %q", got)
	}
	if len(unscoped.ConsumingWorkloads) != 2 {
		t.Fatalf("unscoped consuming_workloads = %d, want 2", len(unscoped.ConsumingWorkloads))
	}

	scoped := BuildProvenanceFromRows(rows, querycontract.RepositoryAccessFilter{
		AllowedRepositoryIDs: []string{"repo-iac-1"},
		Allowed:              map[string]struct{}{"repo-iac-1": {}},
	}, nil, 50)
	if got := querycontract.StringVal(scoped.ProvisioningRepo, "status"); got != "exact" {
		t.Fatalf("scoped provisioning status = %q, want exact (foreign IAC redacted)", got)
	}
	if got := querycontract.StringVal(scoped.ProvisioningRepo, "repo_id"); got != "repo-iac-1" {
		t.Fatalf("scoped provisioning repo_id = %q, want repo-iac-1", got)
	}
	if got := querycontract.StringVal(scoped.BuildRepo, "status"); got != "unresolved" {
		t.Fatalf("scoped build_repo across ungranted instance/repo = %q, want unresolved", got)
	}
	if len(scoped.ConsumingWorkloads) != 1 || querycontract.StringVal(scoped.ConsumingWorkloads[0], "repo_id") != "repo-iac-1" {
		t.Fatalf("scoped consuming_workloads = %#v, want only repo-iac-1", scoped.ConsumingWorkloads)
	}
}

func TestReverseProvenanceCypherBoundsRolesIndependentlyAndPopulatesRepoNameFallback(t *testing.T) {
	t.Parallel()

	// P2-6: per-role bounds ($role_limit) prevent consuming_workload/build rows from starving provisioning.
	for _, stmt := range []string{ReverseProvenanceByCloudUIDsCypher, ReverseProvenanceByStateUIDsCypher} {
		if !strings.Contains(stmt, "LIMIT $role_limit") {
			t.Fatalf("expected per-role LIMIT $role_limit in reverse provenance Cypher:\n%s", stmt)
		}
		if strings.HasSuffix(strings.TrimSpace(stmt), "LIMIT $limit") {
			t.Fatalf("shared outer LIMIT $limit risks starving provisioning rows:\n%s", stmt)
		}
		// P3-10: populate repo_name fallback via DEFINES when DEPLOYMENT_SOURCE is absent.
		if !strings.Contains(stmt, "OPTIONAL MATCH (w)<-[:DEFINES]-(wr:Repository)") || !strings.Contains(stmt, "wr.name") {
			t.Fatalf("expected DEFINES wr.name fallback in consuming_workload arm:\n%s", stmt)
		}
	}
}

func TestReverseProvenanceSetsTruncatedWhenLimitExceededWithoutStarvingProvisioning(t *testing.T) {
	t.Parallel()

	rows := []map[string]any{
		{"role": "consuming_workload", "resolution_path": "uses_workload_instance", "repo_id": "repo-app", "repo_name": "app", "workload_id": "wl:1", "instance_id": "wi:1"},
		{"role": "consuming_workload", "resolution_path": "uses_workload_instance", "repo_id": "repo-app", "repo_name": "app", "workload_id": "wl:2", "instance_id": "wi:2"},
		{"role": "consuming_workload", "resolution_path": "uses_workload_instance", "repo_id": "repo-app", "repo_name": "app", "workload_id": "wl:3", "instance_id": "wi:3"},
		{"role": "provisioning", "resolution_path": "applied_as_matches_state", "repo_id": "repo-iac", "repo_name": "iac", "state_uid": "tsr:1"},
	}

	res := BuildProvenanceFromRows(rows, querycontract.RepositoryAccessFilter{AllScopes: true}, nil, 2)
	if querycontract.StringVal(res.ProvisioningRepo, "status") != "exact" || querycontract.StringVal(res.ProvisioningRepo, "repo_id") != "repo-iac" {
		t.Fatalf("provisioning_repo = %#v, want exact repo-iac", res.ProvisioningRepo)
	}
	if len(res.ConsumingWorkloads) != 2 {
		t.Fatalf("len(ConsumingWorkloads) = %d, want 2", len(res.ConsumingWorkloads))
	}
	if !res.Truncated {
		t.Fatalf("res.Truncated = false, want true when >limit consuming_workload rows exist")
	}
}

type fakeReverseGraph struct {
	runFn func(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

func (f *fakeReverseGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	if f.runFn != nil {
		return f.runFn(ctx, cypher, params)
	}
	return nil, nil
}

func (f *fakeReverseGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

func TestLoadReverseProvenanceAndResolveDNSPassPlusOneLimits(t *testing.T) {
	t.Parallel()

	var sawRoleLimit any
	var sawDNSLimit any
	g := &fakeReverseGraph{
		runFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "MATCH (d:DNSRecord {uid: $dns_id})") {
				sawDNSLimit = params["limit"]
				return []map[string]any{
					{"uid": "dns:1", "id": "dns:1", "record_name": "api.example.com", "cloud_uid": "cloud:1", "edge_type": "ROUTES_TO"},
					{"uid": "dns:1", "id": "dns:1", "record_name": "api.example.com", "cloud_uid": "cloud:2", "edge_type": "ROUTES_TO"},
					{"uid": "dns:1", "id": "dns:1", "record_name": "api.example.com", "cloud_uid": "cloud:3", "edge_type": "ROUTES_TO"},
				}, nil
			}
			sawRoleLimit = params["role_limit"]
			return []map[string]any{
				{"role": "consuming_workload", "resolution_path": "uses_workload_instance", "repo_id": "repo-app", "workload_id": "wl:1", "instance_id": "wi:1"},
				{"role": "consuming_workload", "resolution_path": "uses_workload_instance", "repo_id": "repo-app", "workload_id": "wl:2", "instance_id": "wi:2"},
				{"role": "consuming_workload", "resolution_path": "uses_workload_instance", "repo_id": "repo-app", "workload_id": "wl:3", "instance_id": "wi:3"},
				{"role": "provisioning", "resolution_path": "applied_as_matches_state", "repo_id": "repo-iac", "state_uid": "tsr:1"},
			}, nil
		},
	}

	_, targets, cloudUIDs, dnsTrunc, err := ResolveDNSMetadataAndTargets(
		context.Background(), g, ownership.Checker{}, querycontract.RepositoryAccessFilter{AllScopes: true}, "dns:1", 2,
	)
	if err != nil {
		t.Fatal(err)
	}
	if sawDNSLimit != 3 {
		t.Fatalf("DNS query params[limit] = %#v, want 3 (limit+1)", sawDNSLimit)
	}
	if !dnsTrunc || len(targets) != 2 || len(cloudUIDs) != 2 {
		t.Fatalf("dnsTrunc=%v len(targets)=%d len(cloudUIDs)=%d, want true, 2, 2", dnsTrunc, len(targets), len(cloudUIDs))
	}

	prov, err := LoadReverseProvenance(context.Background(), g, querycontract.RepositoryAccessFilter{AllScopes: true}, []string{"cloud:1"}, nil, "", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	if sawRoleLimit != 3 {
		t.Fatalf("provenance params[role_limit] = %#v, want 3 (limit+1)", sawRoleLimit)
	}
	if !prov.Truncated || querycontract.StringVal(prov.ProvisioningRepo, "repo_id") != "repo-iac" {
		t.Fatalf("prov = %#v, want Truncated=true and ProvisioningRepo=repo-iac", prov)
	}
}

func TestDNSLookupAndMetadataCypherSeekCanonicalUID(t *testing.T) {
	t.Parallel()

	for name, cypher := range map[string]string{
		"LookupDNSCandidatesCypher":          LookupDNSCandidatesCypher,
		"ResolveDNSMetadataAndTargetsCypher": ResolveDNSMetadataAndTargetsCypher,
	} {
		if strings.Contains(cypher, "DNSRecord {id:") {
			t.Errorf("%s must seek :DNSRecord(uid), not unindexed {id: ...}:\n%s", name, cypher)
		}
	}
	if !strings.Contains(LookupDNSCandidatesCypher, "MATCH (d:DNSRecord {uid: $selector})") {
		t.Errorf("LookupDNSCandidatesCypher missing uid seek:\n%s", LookupDNSCandidatesCypher)
	}
	if !strings.Contains(ResolveDNSMetadataAndTargetsCypher, "MATCH (d:DNSRecord {uid: $dns_id})") {
		t.Errorf("ResolveDNSMetadataAndTargetsCypher missing uid seek:\n%s", ResolveDNSMetadataAndTargetsCypher)
	}
}

func TestAttachReverseTraceProvenancePrefersCloudResourceUID(t *testing.T) {
	t.Parallel()

	var seenUIDs []string
	g := &fakeReverseGraph{
		runFn: func(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
			if raw, ok := params["cloud_uids"].([]string); ok {
				seenUIDs = append([]string(nil), raw...)
			}
			return []map[string]any{
				{"role": "provisioning", "resolution_path": "applied_as_matches_state", "repo_id": "repo-iac", "state_uid": "tsr:1"},
			}, nil
		},
	}

	resp := map[string]any{"paths": []map[string]any{}, "count": 0}
	start := &deployment.ResolvedImpactAnchor{
		ID:     "legacy-cr-id",
		UID:    "aws:s3:us-east-1:111:bucket:orders",
		Label:  "CloudResource",
		Labels: []string{"CloudResource"},
	}
	var paths []map[string]any
	err := AttachReverseTraceProvenance(
		context.Background(), g, ownership.Checker{}, querycontract.RepositoryAccessFilter{AllScopes: true},
		start, 10, resp, &paths,
	)
	if err != nil {
		t.Fatalf("AttachReverseTraceProvenance() err = %v", err)
	}
	if len(seenUIDs) != 1 || seenUIDs[0] != start.UID {
		t.Fatalf("cloud_uids = %v, want [%q]", seenUIDs, start.UID)
	}
}
