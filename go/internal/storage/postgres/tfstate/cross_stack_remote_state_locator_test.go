// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"testing"

	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

// TestRemoteStateLocatorHashMatchesOwnerLocators pins the consumer-side
// locator each terraform_remote_state backend hashes. The remote (HCP
// Terraform / Terraform Enterprise) rows must equal the collector's owner-side
// scope locator "tfe://<hostname>/<organization>/<workspace>" under backend
// kind "remote", with the "cloud" alias folded into "remote" and the
// hostname defaulting to app.terraform.io.
func TestRemoteStateLocatorHashMatchesOwnerLocators(t *testing.T) {
	t.Parallel()

	tfeHash := coretfstate.ScopeLocatorHash("remote", "tfe://app.terraform.io/acme/network-prod")
	tests := []struct {
		name string
		kind string
		cfg  map[string]any
		want string
	}{
		{
			name: "s3",
			kind: "s3",
			cfg:  map[string]any{"bucket": "tfstate", "key": "stack/terraform.tfstate"},
			want: coretfstate.ScopeLocatorHash("s3", "s3://tfstate/stack/terraform.tfstate"),
		},
		{
			name: "local",
			kind: "local",
			cfg:  map[string]any{"path": "../stack/terraform.tfstate"},
			want: coretfstate.ScopeLocatorHash("local", "../stack/terraform.tfstate"),
		},
		{
			name: "gcs",
			kind: "gcs",
			cfg:  map[string]any{"bucket": "tfstate", "prefix": "/stack"},
			want: coretfstate.ScopeLocatorHash("gcs", "gs://tfstate/stack"),
		},
		{
			name: "azurerm",
			kind: "azurerm",
			cfg:  map[string]any{"storage_account_name": "acct", "container_name": "state", "key": "stack.tfstate"},
			want: coretfstate.ScopeLocatorHash("azurerm", "azurerm://acct/state/stack.tfstate"),
		},
		{
			name: "remote parser flat workspace with default hostname",
			kind: "remote",
			cfg:  map[string]any{"organization": "acme", "workspace": "network-prod"},
			want: tfeHash,
		},
		{
			name: "remote parser workspaces.name with explicit hostname",
			kind: "remote",
			cfg:  map[string]any{"hostname": " APP.Terraform.io ", "organization": "acme", "workspaces.name": "network-prod"},
			want: tfeHash,
		},
		{
			name: "remote state nested workspaces object",
			kind: "remote",
			cfg:  map[string]any{"organization": "acme", "workspaces": map[string]any{"name": "network-prod"}},
			want: tfeHash,
		},
		{
			name: "cloud alias hashes as remote",
			kind: "cloud",
			cfg:  map[string]any{"organization": "acme", "workspaces": map[string]any{"name": "network-prod"}},
			want: tfeHash,
		},
		{
			name: "terraform enterprise hostname",
			kind: "remote",
			cfg:  map[string]any{"hostname": "tfe.example.com", "organization": "acme", "workspace": "network-prod"},
			want: coretfstate.ScopeLocatorHash("remote", "tfe://tfe.example.com/acme/network-prod"),
		},
		{
			name: "remote workspace prefix names no single state",
			kind: "remote",
			cfg:  map[string]any{"organization": "acme", "workspaces": map[string]any{"prefix": "network-"}},
		},
		{
			name: "remote without organization",
			kind: "remote",
			cfg:  map[string]any{"workspace": "network-prod"},
		},
		{
			name: "remote organization containing a slash",
			kind: "remote",
			cfg:  map[string]any{"organization": "acme/evil", "workspace": "network-prod"},
		},
		{
			name: "unsupported backend",
			kind: "consul",
			cfg:  map[string]any{"path": "stack"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := remoteStateLocatorHash(tc.kind, tc.cfg); got != tc.want {
				t.Fatalf("remoteStateLocatorHash(%q, %#v) = %q, want %q", tc.kind, tc.cfg, got, tc.want)
			}
		})
	}
}

func TestRemoteStateTFELocatorPrefersFlatWorkspaceOverNested(t *testing.T) {
	t.Parallel()

	want := coretfstate.ScopeLocatorHash("remote", "tfe://app.terraform.io/acme/network-prod")
	cfg := map[string]any{
		"organization": "acme",
		"workspace":    "network-prod",
		"workspaces":   map[string]any{"name": "shadowed-workspace"},
	}
	if got := remoteStateLocatorHash("remote", cfg); got != want {
		t.Fatalf("remoteStateLocatorHash(remote, %#v) = %q, want %q", cfg, got, want)
	}
}
