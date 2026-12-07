// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"testing"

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
