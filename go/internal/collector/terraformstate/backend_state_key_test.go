// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformstate

import "testing"

// TestEvaluateBackendStateKeys pins issue #12701: an S3 backend whose key
// resolves exactly yields a state-key candidate even when its bucket does
// not resolve, so the cross-repo (backend_kind, key) fallback can still see
// the owner. Unresolvable keys, workspace prefixes, and other backend kinds
// yield nothing.
func TestEvaluateBackendStateKeys(t *testing.T) {
	t.Parallel()

	got := EvaluateBackendStateKeys("repo-a", BackendConfigContext{
		Backends: []map[string]any{
			{
				"backend_kind": "s3", "bucket": "${var.env}-tfstate", "bucket_is_literal": false,
				"key": "stack-a/terraform.tfstate", "key_is_literal": true, "path": "backend.tf", "line_number": 2,
			},
			{
				"backend_kind": "s3", "bucket": "var.bucket", "bucket_is_literal": false,
				"key": "stack-b/terraform.tfstate", "key_is_literal": true, "path": "b/backend.tf", "line_number": 2,
			},
			{
				"backend_kind": "s3", "bucket": "fixed", "bucket_is_literal": true,
				"key": "${var.key}", "key_is_literal": false, "path": "c/backend.tf", "line_number": 2,
			},
			{
				"backend_kind": "s3", "bucket": "fixed", "bucket_is_literal": true,
				"key": "d/terraform.tfstate", "key_is_literal": true, "workspace_key_prefix": "env", "path": "d/backend.tf", "line_number": 2,
			},
			{"backend_kind": "gcs", "bucket": "fixed", "bucket_is_literal": true, "path": "e/backend.tf", "line_number": 2},
		},
		Variables: []map[string]any{
			{"name": "bucket", "default": "resolved-bucket", "path": "b/variables.tf"},
		},
	})
	if len(got) != 2 {
		t.Fatalf("EvaluateBackendStateKeys() = %#v, want 2 candidates", got)
	}
	if got[0].StateKey != "stack-a/terraform.tfstate" || got[0].BucketExact || got[0].Bucket != "" {
		t.Fatalf("candidate[0] = %#v, want unresolved bucket with literal key", got[0])
	}
	if got[0].BackendKind != BackendS3 || got[0].BackendUID == "" {
		t.Fatalf("candidate[0] = %#v, want s3 kind and a backend uid", got[0])
	}
	if got[1].StateKey != "stack-b/terraform.tfstate" || !got[1].BucketExact || got[1].Bucket != "resolved-bucket" {
		t.Fatalf("candidate[1] = %#v, want bucket resolved from the variable default", got[1])
	}
}
