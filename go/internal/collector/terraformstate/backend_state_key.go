// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformstate

import "strings"

// BackendStateKeyCandidate is one config-side S3 backend block reduced to the
// parts the cross-repo terraform_remote_state unique-key fallback compares
// (issue #12701). Unlike DiscoveryCandidate it survives an unresolved bucket:
// a backend declared as `bucket = "${var.env}-tfstate"` still owns its state
// key, and the fallback must see that owner to resolve or to fail closed as
// ambiguous.
type BackendStateKeyCandidate struct {
	// BackendKind is always BackendS3 today: the gcs and azurerm backends are
	// not modeled by EvaluateBackendConfig either, so no owner exists for them.
	BackendKind BackendKind
	// StateKey is the exactly resolved S3 object key.
	StateKey string
	// Bucket is the exactly resolved bucket, or "" when BucketExact is false.
	Bucket string
	// BucketExact reports whether the bucket resolved to an exact literal,
	// directly or through a variable default or local.
	BucketExact bool
	// BackendUID identifies the canonical TerraformBackend graph node, when
	// derivable from the row's path and line.
	BackendUID string
}

// EvaluateBackendStateKeys returns one BackendStateKeyCandidate per S3
// backend whose key resolves exactly, using the same variable/local
// resolution EvaluateBackendConfig applies. A backend with an unresolved key,
// a key ending in "/", or a workspace_key_prefix (Terraform Cloud/Enterprise
// only) yields nothing: the fallback never guesses a key.
func EvaluateBackendStateKeys(repoID string, contextValue BackendConfigContext) []BackendStateKeyCandidate {
	out := make([]BackendStateKeyCandidate, 0, len(contextValue.Backends))
	for _, backend := range contextValue.Backends {
		if strings.TrimSpace(backendStringValue(backend, "backend_kind", "name")) != string(BackendS3) {
			continue
		}
		if strings.TrimSpace(backendStringValue(backend, "workspace_key_prefix")) != "" {
			continue
		}
		resolution := newBackendResolutionContext(contextValue, backendStringValue(backend, "path"))
		key, keyOK := resolveBackendConfigAttribute(backend, "key", resolution)
		if !keyOK || key == "" || strings.HasSuffix(key, "/") {
			continue
		}
		bucket, bucketOK := resolveBackendConfigAttribute(backend, "bucket", resolution)
		if !bucketOK || bucket == "" {
			bucket, bucketOK = "", false
		}
		out = append(out, BackendStateKeyCandidate{
			BackendKind: BackendS3,
			StateKey:    key,
			Bucket:      bucket,
			BucketExact: bucketOK,
			BackendUID:  terraformBackendUID(repoID, contextValue.RepoLocalPath, backend),
		})
	}
	return out
}
