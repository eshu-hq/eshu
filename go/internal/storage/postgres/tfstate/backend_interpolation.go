// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"encoding/json"
	"log/slog"
	"strings"

	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

type terraformBackendFactContext struct {
	Backends         []map[string]any `json:"terraform_backends"`
	Variables        []map[string]any `json:"terraform_variables"`
	Locals           []map[string]any `json:"terraform_locals"`
	Tfvars           []map[string]any `json:"terraform_tfvars,omitempty"`
	TerragruntInputs []map[string]any `json:"terragrunt_inputs,omitempty"`
}

// terraformBackendCandidatesFromContext derives candidates for one repo
// generation's parsed backend/variable/local facts. repoLocalPath is the
// repository checkout root (repository.payload->>'local_path') for that same
// generation; it is required to compute an absolute BackendLocal locator
// (issue #5594) and is safe to leave blank for callers that only need
// S3-shaped candidates (BackendLocal simply resolves to no candidate).
func terraformBackendCandidatesFromContext(
	repoID string,
	repoLocalPath string,
	contextValue terraformBackendFactContext,
) []coretfstate.DiscoveryCandidate {
	return coretfstate.EvaluateBackendConfig(
		repoID,
		coretfstate.BackendConfigContext{
			Backends:         contextValue.Backends,
			Variables:        contextValue.Variables,
			Locals:           contextValue.Locals,
			Tfvars:           contextValue.Tfvars,
			TerragruntInputs: contextValue.TerragruntInputs,
			RepoLocalPath:    repoLocalPath,
		},
	).Candidates
}

func mergeTerraformBackendFactContext(
	dst terraformBackendFactContext,
	src terraformBackendFactContext,
) terraformBackendFactContext {
	dst.Backends = append(dst.Backends, src.Backends...)
	dst.Variables = append(dst.Variables, src.Variables...)
	dst.Locals = append(dst.Locals, src.Locals...)
	dst.Tfvars = append(dst.Tfvars, src.Tfvars...)
	dst.TerragruntInputs = append(dst.TerragruntInputs, src.TerragruntInputs...)
	return dst
}

// contextNeedsBackendVarInputs reports whether a repo-generation context still
// has an S3 backend with a non-literal attribute that failed to resolve from
// base variables/locals alone and may resolve from *.tfvars or Terragrunt
// inputs. When requireFullCandidate is true (locator lookup), region is also
// required; when false (state-key lookup), bucket and key suffice.
func contextNeedsBackendVarInputs(
	repoID string,
	repoLocalPath string,
	contextValue terraformBackendFactContext,
	requireFullCandidate bool,
) bool {
	if len(contextValue.Backends) == 0 {
		return false
	}
	if len(contextValue.Tfvars) > 0 || len(contextValue.TerragruntInputs) > 0 {
		return false
	}
	var dynamicBackends []map[string]any
	for _, b := range contextValue.Backends {
		kind, _ := b["backend_kind"].(string)
		if strings.TrimSpace(kind) == "" {
			kind, _ = b["name"].(string)
		}
		if strings.TrimSpace(kind) != string(coretfstate.BackendS3) {
			continue
		}
		if wsp, _ := b["workspace_key_prefix"].(string); strings.TrimSpace(wsp) != "" {
			continue
		}
		bucketLit := backendBoolFlag(b, "bucket_is_literal")
		keyLit := backendBoolFlag(b, "key_is_literal")
		regionLit := !requireFullCandidate || backendBoolFlag(b, "region_is_literal")
		if bucketLit && keyLit && regionLit {
			continue
		}
		dynamicBackends = append(dynamicBackends, b)
	}
	if len(dynamicBackends) == 0 {
		return false
	}
	baseCtx := coretfstate.BackendConfigContext{
		Backends:      dynamicBackends,
		Variables:     contextValue.Variables,
		Locals:        contextValue.Locals,
		RepoLocalPath: repoLocalPath,
	}
	if requireFullCandidate {
		cands := coretfstate.EvaluateBackendConfig(repoID, baseCtx).Candidates
		return len(cands) < len(dynamicBackends)
	}
	cands := coretfstate.EvaluateBackendStateKeys(repoID, baseCtx)
	exactCount := 0
	for _, cand := range cands {
		if cand.BucketExact {
			exactCount++
		}
	}
	return exactCount < len(dynamicBackends)
}

func backendBoolFlag(m map[string]any, key string) bool {
	switch v := m[key].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	default:
		return false
	}
}

// appendBackendVarInputToContext appends parser-emitted *.tfvars /
// *.tfvars.json scalar maps or a Terragrunt inputs array into dst. content
// is the JSON encoding of parsed_file_data.tfvars_scalar_values.
func appendBackendVarInputToContext(
	dst *terraformBackendFactContext,
	relPath string,
	content string,
	rawTG []byte,
) {
	relPath = strings.TrimSpace(relPath)
	lowerPath := strings.ToLower(relPath)
	if strings.HasSuffix(lowerPath, ".tfvars") || strings.HasSuffix(lowerPath, ".tfvars.json") {
		row := map[string]any{"path": relPath}
		trimmed := strings.TrimSpace(content)
		if strings.HasPrefix(trimmed, "{") {
			var scalars map[string]any
			if err := json.Unmarshal([]byte(trimmed), &scalars); err == nil && len(scalars) > 0 {
				row["tfvars_scalar_values"] = scalars
			}
		}
		if _, ok := row["tfvars_scalar_values"]; ok {
			dst.Tfvars = append(dst.Tfvars, row)
		} else {
			slog.Warn("skipping tfvars row without structured tfvars_scalar_values",
				"path", relPath,
				"reason", "missing_tfvars_scalar_values",
			)
		}
	}
	switch strings.TrimSpace(string(rawTG)) {
	case "", "[]", "null":
	default:
		var decoded []map[string]any
		if decErr := json.Unmarshal(rawTG, &decoded); decErr == nil {
			for _, item := range decoded {
				if _, hasPath := item["path"]; !hasPath && relPath != "" {
					item["path"] = relPath
				}
				dst.TerragruntInputs = append(dst.TerragruntInputs, item)
			}
		}
	}
}

func decodeTerraformBackendFactContext(rawContext []byte) (terraformBackendFactContext, error) {
	trimmed := strings.TrimSpace(string(rawContext))
	if trimmed == "" {
		return terraformBackendFactContext{}, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var backends []map[string]any
		if err := json.Unmarshal(rawContext, &backends); err != nil {
			return terraformBackendFactContext{}, err
		}
		return terraformBackendFactContext{Backends: backends}, nil
	}

	var contextValue terraformBackendFactContext
	if err := json.Unmarshal(rawContext, &contextValue); err != nil {
		return terraformBackendFactContext{}, err
	}
	return contextValue, nil
}
