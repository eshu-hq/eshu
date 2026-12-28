// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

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
	// directly or through a variable default, local, tfvars, or Terragrunt input.
	BucketExact bool
	// Account carries an optional normalized cloud account identifier resolved
	// from the matching tfvars/Terragrunt overlay, bucket, or path.
	Account string
	// Environment carries an optional normalized environment token (e.g. qa,
	// prod) resolved from the matching tfvars/Terragrunt overlay, bucket, or path.
	Environment string
	// BackendUID identifies the canonical TerraformBackend graph node, when
	// derivable from the row's path and line.
	BackendUID string
}

// EvaluateBackendStateKeys returns one BackendStateKeyCandidate per resolved
// S3 backend evaluation, applying variable defaults, locals, scoped *.tfvars /
// *.tfvars.json files, and Terragrunt inputs. A backend with an unresolved key,
// a key ending in "/", or a workspace_key_prefix (Terraform Cloud/Enterprise
// only) yields nothing: the fallback never guesses a key.
func EvaluateBackendStateKeys(repoID string, contextValue BackendConfigContext) []BackendStateKeyCandidate {
	out := make([]BackendStateKeyCandidate, 0, len(contextValue.Backends))
	seen := make(map[BackendStateKeyCandidate]struct{}, len(contextValue.Backends))
	appendUnique := func(cand BackendStateKeyCandidate) {
		if _, dup := seen[cand]; dup {
			return
		}
		seen[cand] = struct{}{}
		out = append(out, cand)
	}

	for _, backend := range contextValue.Backends {
		if strings.TrimSpace(backendStringValue(backend, "backend_kind", "name")) != string(BackendS3) {
			continue
		}
		if strings.TrimSpace(backendStringValue(backend, "workspace_key_prefix")) != "" {
			continue
		}
		backendPath := backendStringValue(backend, "path")
		baseRes := newBackendResolutionContext(contextValue, backendPath)
		uid := terraformBackendUID(repoID, contextValue.RepoLocalPath, backend)

		overlays := collectBackendVarOverlays(contextValue, backendPath)
		baseKey, baseKeyOK := resolveBackendConfigAttribute(backend, "key", baseRes)
		if !baseKeyOK || baseKey == "" || strings.HasSuffix(baseKey, "/") {
			baseKey, baseKeyOK = "", false
		}
		baseBucket, baseBucketOK := resolveBackendConfigAttribute(backend, "bucket", baseRes)
		if !baseBucketOK || baseBucket == "" {
			baseBucket, baseBucketOK = "", false
		}

		overlayCandidates := make([]BackendStateKeyCandidate, 0, len(overlays))
		anyOverlayImproved := false
		for _, ov := range overlays {
			res := baseRes.withVariableOverlay(ov.values)
			key, keyOK := resolveBackendConfigAttribute(backend, "key", res)
			if !keyOK || key == "" || strings.HasSuffix(key, "/") {
				continue
			}
			bucket, bucketOK := resolveBackendConfigAttribute(backend, "bucket", res)
			if !bucketOK || bucket == "" {
				bucket, bucketOK = "", false
			}
			acct, env := ExtractScopeContext(bucket, "", ov.sourcePath, ov.values)
			if acct == "" || env == "" {
				bAcct, bEnv := ExtractScopeContext(bucket, "", backendPath, res.variables)
				if acct == "" {
					acct = bAcct
				}
				if env == "" {
					env = bEnv
				}
			}
			if bucketOK || !baseKeyOK {
				anyOverlayImproved = true
			}
			overlayCandidates = append(overlayCandidates, BackendStateKeyCandidate{
				BackendKind: BackendS3,
				StateKey:    key,
				Bucket:      bucket,
				BucketExact: bucketOK,
				Account:     acct,
				Environment: env,
				BackendUID:  uid,
			})
		}

		if anyOverlayImproved {
			for _, cand := range overlayCandidates {
				if !cand.BucketExact && baseBucketOK {
					continue
				}
				appendUnique(cand)
			}
			continue
		}

		if !baseKeyOK {
			continue
		}
		acct, env := ExtractScopeContext(baseBucket, "", backendPath, baseRes.variables)
		appendUnique(BackendStateKeyCandidate{
			BackendKind: BackendS3,
			StateKey:    baseKey,
			Bucket:      baseBucket,
			BucketExact: baseBucketOK,
			Account:     acct,
			Environment: env,
			BackendUID:  uid,
		})
	}
	return out
}

func evaluateBackendConfigOverlays(
	repoID string,
	backend map[string]any,
	baseRes backendResolutionContext,
	contextValue BackendConfigContext,
) []DiscoveryCandidate {
	if len(contextValue.Tfvars) == 0 && len(contextValue.TerragruntInputs) == 0 {
		return nil
	}
	backendPath := backendStringValue(backend, "path")
	overlays := collectBackendVarOverlays(contextValue, backendPath)
	if len(overlays) == 0 {
		return nil
	}
	out := make([]DiscoveryCandidate, 0, len(overlays))
	seen := make(map[StateKey]struct{}, len(overlays))
	for _, ov := range overlays {
		res := baseRes.withVariableOverlay(ov.values)
		cand, ok := backendConfigCandidate(repoID, backend, res, contextValue.RepoLocalPath)
		if !ok {
			continue
		}
		if _, dup := seen[cand.State]; dup {
			continue
		}
		seen[cand.State] = struct{}{}
		out = append(out, cand)
	}
	return out
}
