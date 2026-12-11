// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import "testing"

func TestCloudAdmissionFenceScope(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		evidenceSource string
		scopeID        string
		wantProvider   string
		wantPrefix     string
	}{
		{
			name:           "aws canonical account scope from evidence source",
			evidenceSource: "reducer/aws-resources",
			scopeID:        "aws:111122223333:us-east-1",
			wantProvider:   "aws",
			wantPrefix:     "aws:111122223333",
		},
		{
			name:           "aws scope with single segment falls back to provider only",
			evidenceSource: "reducer/aws-resources",
			scopeID:        "aws",
			wantProvider:   "aws",
			wantPrefix:     "",
		},
		{
			name:           "aws scope with mismatched prefix falls back to provider only",
			evidenceSource: "reducer/aws-resources",
			scopeID:        "cloudflare:acct-1:zone",
			wantProvider:   "aws",
			wantPrefix:     "",
		},
		{
			name:           "aws scope with blank account falls back to provider only",
			evidenceSource: "reducer/aws-resources",
			scopeID:        "aws:   :us-east-1",
			wantProvider:   "aws",
			wantPrefix:     "",
		},
		{
			name:           "cloudflare canonical account scope",
			evidenceSource: "reducer/cloudflare-resource",
			scopeID:        "cloudflare:acct-1:dns",
			wantProvider:   "cloudflare",
			wantPrefix:     "cloudflare:acct-1",
		},
		{
			name:           "gcp canonical project scope",
			evidenceSource: "reducer/gcp-resources",
			scopeID:        "gcp:project:proj-1:compute",
			wantProvider:   "gcp",
			wantPrefix:     "gcp:project:proj-1",
		},
		{
			name:           "gcp scope missing third segment falls back to provider only",
			evidenceSource: "reducer/gcp-resources",
			scopeID:        "gcp:project",
			wantProvider:   "gcp",
			wantPrefix:     "",
		},
		{
			name:           "gcp scope wrong provider token falls back to provider only",
			evidenceSource: "reducer/gcp-resources",
			scopeID:        "aws:project:proj-1",
			wantProvider:   "gcp",
			wantPrefix:     "",
		},
		{
			name:           "gcp scope wrong middle token falls back to provider only",
			evidenceSource: "reducer/gcp-resources",
			scopeID:        "gcp:folder:proj-1",
			wantProvider:   "gcp",
			wantPrefix:     "",
		},
		{
			name:           "gcp scope blank project falls back to provider only",
			evidenceSource: "reducer/gcp-resources",
			scopeID:        "gcp:project:   ",
			wantProvider:   "gcp",
			wantPrefix:     "",
		},
		{
			name:           "azure canonical tenant-first subscription scope",
			evidenceSource: "reducer/azure-resources",
			scopeID:        "azure:tenant-a:subscription:sub-1:all:all:resource_graph",
			wantProvider:   "azure",
			wantPrefix:     "azure:tenant-a:subscription:sub-1",
		},
		{
			name:           "azure scope missing fourth segment falls back to provider only",
			evidenceSource: "reducer/azure-resources",
			scopeID:        "azure:tenant-a:subscription",
			wantProvider:   "azure",
			wantPrefix:     "",
		},
		{
			name:           "azure scope wrong provider token falls back to provider only",
			evidenceSource: "reducer/azure-resources",
			scopeID:        "aws:tenant-a:subscription:sub-1",
			wantProvider:   "azure",
			wantPrefix:     "",
		},
		{
			name:           "azure scope blank tenant falls back to provider only",
			evidenceSource: "reducer/azure-resources",
			scopeID:        "azure:  :subscription:sub-1",
			wantProvider:   "azure",
			wantPrefix:     "",
		},
		{
			name:           "azure scope wrong third token falls back to provider only",
			evidenceSource: "reducer/azure-resources",
			scopeID:        "azure:tenant-a:management:sub-1",
			wantProvider:   "azure",
			wantPrefix:     "",
		},
		{
			name:           "azure scope blank subscription falls back to provider only",
			evidenceSource: "reducer/azure-resources",
			scopeID:        "azure:tenant-a:subscription:   ",
			wantProvider:   "azure",
			wantPrefix:     "",
		},
		{
			name:           "provider derived from scope when evidence source empty",
			evidenceSource: "",
			scopeID:        "cloudflare:acct-2:zones",
			wantProvider:   "cloudflare",
			wantPrefix:     "cloudflare:acct-2",
		},
		{
			name:           "single-segment scope with empty evidence source fails closed globally",
			evidenceSource: "",
			scopeID:        "cloudflare",
			wantProvider:   "",
			wantPrefix:     "",
		},
		{
			name:           "known evidence source with empty scope keeps provider only",
			evidenceSource: "reducer/aws-resources",
			scopeID:        "   ",
			wantProvider:   "aws",
			wantPrefix:     "",
		},
		{
			name:           "unknown evidence source and unknown scope fails closed globally",
			evidenceSource: "reducer/custom",
			scopeID:        "custom:acct-1:region",
			wantProvider:   "",
			wantPrefix:     "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotProvider, gotPrefix := CloudAdmissionFenceScope(tc.evidenceSource, tc.scopeID)
			if gotProvider != tc.wantProvider || gotPrefix != tc.wantPrefix {
				t.Fatalf("CloudAdmissionFenceScope(%q, %q) = (%q, %q), want (%q, %q)",
					tc.evidenceSource, tc.scopeID, gotProvider, gotPrefix, tc.wantProvider, tc.wantPrefix)
			}
		})
	}
}
