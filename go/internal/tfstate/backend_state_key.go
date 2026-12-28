// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"fmt"
	pathpkg "path"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	hcljson "github.com/hashicorp/hcl/v2/json"
	"github.com/zclconf/go-cty/cty"
)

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

// parseTfvarsContent parses a .tfvars or .tfvars.json file body and returns
// only exact, non-redacted scalar variable assignments. Dynamic expressions,
// redacted markers, and malformed files fail closed without error.
func parseTfvarsContent(filePath, content string) map[string]string {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	var (
		parsed *hcl.File
		diags  hcl.Diagnostics
	)
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(filePath)), ".json") {
		parsed, diags = hcljson.Parse([]byte(content), filePath)
	} else {
		parsed, diags = hclsyntax.ParseConfig([]byte(content), filePath, hcl.InitialPos)
	}
	if diags.HasErrors() || parsed == nil || parsed.Body == nil {
		return nil
	}
	attrs, _ := parsed.Body.JustAttributes()
	if len(attrs) == 0 {
		return nil
	}
	out := make(map[string]string, len(attrs))
	for name, attr := range attrs {
		val, valDiags := attr.Expr.Value(nil)
		if valDiags.HasErrors() || !val.IsKnown() || val.IsNull() {
			continue
		}
		strVal, ok := ctyScalarToExactString(val)
		if !ok {
			continue
		}
		out[strings.TrimSpace(name)] = strVal
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func ctyScalarToExactString(val cty.Value) (string, bool) {
	switch val.Type() {
	case cty.String:
		return sanitizeExactVarScalar(val.AsString())
	case cty.Number:
		bf := val.AsBigFloat()
		if bf == nil {
			return "", false
		}
		return sanitizeExactVarScalar(bf.Text('f', -1))
	case cty.Bool:
		if val.True() {
			return "true", true
		}
		return "false", true
	default:
		return "", false
	}
}

func sanitizeExactVarScalar(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		trimmed = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	}
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "redacted:") {
		return "", false
	}
	if !isExactBackendConfigValue(trimmed) {
		return "", false
	}
	return trimmed, true
}

func anyScalarToExactString(raw any) (string, bool) {
	switch v := raw.(type) {
	case string:
		return sanitizeExactVarScalar(v)
	case int:
		return fmt.Sprintf("%d", v), true
	case int64:
		return fmt.Sprintf("%d", v), true
	case float64:
		if v == float64(int64(v)) {
			return fmt.Sprintf("%d", int64(v)), true
		}
		return fmt.Sprintf("%g", v), true
	case bool:
		if v {
			return "true", true
		}
		return "false", true
	default:
		return "", false
	}
}

type backendVarOverlay struct {
	sourcePath string
	values     map[string]string
}

func normalizeBackendConfigPath(repoLocalPath, rawPath string) string {
	if rel := backendSourceRelativePath(repoLocalPath, rawPath); rel != "" {
		return rel
	}
	return cleanBackendConfigRelativePath(rawPath)
}

func collectBackendVarOverlays(contextValue BackendConfigContext, backendPath string) []backendVarOverlay {
	if len(contextValue.Tfvars) == 0 && len(contextValue.TerragruntInputs) == 0 {
		return nil
	}
	moduleDir := backendModuleDir(normalizeBackendConfigPath(contextValue.RepoLocalPath, backendPath))

	tfvarsByPath := make(map[string]map[string]string)
	for _, row := range contextValue.Tfvars {
		varPath := normalizeBackendConfigPath(contextValue.RepoLocalPath, backendStringValue(row, "path", "relative_path"))
		varDir := backendModuleDir(varPath)
		if varDir != moduleDir && !isScopedEnvVarSubdir(moduleDir, varDir) {
			continue
		}
		dst := tfvarsByPath[varPath]
		if dst == nil {
			dst = make(map[string]string)
			tfvarsByPath[varPath] = dst
		}
		if content := backendStringValue(row, "content"); content != "" {
			for k, v := range parseTfvarsContent(varPath, content) {
				dst[k] = v
			}
		}
		if valuesMap, ok := row["values"].(map[string]any); ok {
			for k, rawVal := range valuesMap {
				if val, ok := anyScalarToExactString(rawVal); ok {
					dst[strings.TrimSpace(k)] = val
				}
			}
		}
		if name := strings.TrimSpace(backendStringValue(row, "name")); name != "" {
			if rawVal, exists := row["value"]; exists {
				if val, ok := anyScalarToExactString(rawVal); ok {
					dst[name] = val
				}
			}
		}
	}

	tgByPath := make(map[string]map[string]string)
	for _, row := range contextValue.TerragruntInputs {
		inputPath := normalizeBackendConfigPath(contextValue.RepoLocalPath, backendStringValue(row, "path", "relative_path"))
		inputDir := backendModuleDir(inputPath)
		if !isTerragruntInputInScope(moduleDir, inputDir) {
			continue
		}
		dst := tgByPath[inputPath]
		if dst == nil {
			dst = make(map[string]string)
			tgByPath[inputPath] = dst
		}
		if inputsMap, ok := row["inputs"].(map[string]any); ok {
			for k, rawVal := range inputsMap {
				if val, ok := anyScalarToExactString(rawVal); ok {
					dst[strings.TrimSpace(k)] = val
				}
			}
		}
		if name := strings.TrimSpace(backendStringValue(row, "name")); name != "" {
			for _, valueKey := range []string{"value", "raw_value", "default"} {
				if rawVal, exists := row[valueKey]; exists {
					if val, ok := anyScalarToExactString(rawVal); ok {
						dst[name] = val
						break
					}
				}
			}
		}
	}

	overlays := make([]backendVarOverlay, 0, len(tfvarsByPath)+len(tgByPath))

	tfvarsPaths := make([]string, 0, len(tfvarsByPath))
	for p, vals := range tfvarsByPath {
		if len(vals) > 0 {
			tfvarsPaths = append(tfvarsPaths, p)
		}
	}
	sort.Strings(tfvarsPaths)
	for _, p := range tfvarsPaths {
		overlays = append(overlays, backendVarOverlay{sourcePath: p, values: tfvarsByPath[p]})
	}

	if len(tgByPath) > 0 {
		var ancestorPaths, leafPaths []string
		for p, vals := range tgByPath {
			if len(vals) == 0 {
				continue
			}
			dir := backendModuleDir(p)
			if dir != moduleDir && isAncestorDir(dir, moduleDir) {
				ancestorPaths = append(ancestorPaths, p)
			} else {
				leafPaths = append(leafPaths, p)
			}
		}
		sort.Slice(ancestorPaths, func(i, j int) bool {
			di := dirDepth(backendModuleDir(ancestorPaths[i]))
			dj := dirDepth(backendModuleDir(ancestorPaths[j]))
			if di != dj {
				return di < dj
			}
			return ancestorPaths[i] < ancestorPaths[j]
		})
		sort.Strings(leafPaths)

		if len(leafPaths) == 0 && len(ancestorPaths) > 0 {
			merged := make(map[string]string)
			for _, ap := range ancestorPaths {
				for k, v := range tgByPath[ap] {
					merged[k] = v
				}
			}
			overlays = append(overlays, backendVarOverlay{
				sourcePath: ancestorPaths[len(ancestorPaths)-1],
				values:     merged,
			})
		} else {
			for _, lp := range leafPaths {
				leafDir := backendModuleDir(lp)
				merged := make(map[string]string)
				for _, ap := range ancestorPaths {
					ancDir := backendModuleDir(ap)
					if isAncestorDir(ancDir, leafDir) || isAncestorDir(ancDir, moduleDir) {
						for k, v := range tgByPath[ap] {
							merged[k] = v
						}
					}
				}
				for k, v := range tgByPath[lp] {
					merged[k] = v
				}
				overlays = append(overlays, backendVarOverlay{sourcePath: lp, values: merged})
			}
		}
	}

	return overlays
}

var scopedEnvVarDirNames = map[string]struct{}{
	"env":          {},
	"envs":         {},
	"environment":  {},
	"environments": {},
	"tfvars":       {},
	"vars":         {},
	"varfiles":     {},
	"config":       {},
	"configs":      {},
}

func isScopedEnvVarSubdir(moduleDir, varDir string) bool {
	if varDir == "" {
		return false
	}
	var rel string
	if moduleDir == "" {
		rel = varDir
	} else {
		prefix := moduleDir + "/"
		if !strings.HasPrefix(varDir, prefix) {
			return false
		}
		rel = strings.TrimPrefix(varDir, prefix)
	}
	firstSeg, _, _ := strings.Cut(rel, "/")
	_, ok := scopedEnvVarDirNames[strings.ToLower(firstSeg)]
	return ok
}

func isTerragruntInputInScope(moduleDir, inputDir string) bool {
	if inputDir == moduleDir {
		return true
	}
	if isAncestorDir(inputDir, moduleDir) {
		return true
	}
	return isScopedEnvVarSubdir(moduleDir, inputDir)
}

func isAncestorDir(ancestor, child string) bool {
	if ancestor == "" {
		return child != ""
	}
	return strings.HasPrefix(child, ancestor+"/")
}

func dirDepth(dir string) int {
	if dir == "" {
		return 0
	}
	return strings.Count(dir, "/") + 1
}

// ParseS3BucketFromLocator extracts the bucket name from an "s3://bucket/key"
// locator string. Returns "" for non-S3 or malformed locators.
func ParseS3BucketFromLocator(locator string) string {
	trimmed := strings.TrimSpace(locator)
	rest, ok := strings.CutPrefix(trimmed, "s3://")
	if !ok {
		return ""
	}
	bucket, _, _ := strings.Cut(rest, "/")
	return strings.TrimSpace(bucket)
}

// ExtractScopeContext derives optional, normalized (account, environment)
// disambiguation hints from explicit variables, S3 bucket/source-key locators,
// and file paths. Conflicting environment tokens inside one signal fail closed
// to "".
func ExtractScopeContext(bucket, sourceKey, filePath string, vars map[string]string) (account, environment string) {
	if bucket == "" && sourceKey != "" {
		bucket = ParseS3BucketFromLocator(sourceKey)
	}

	for _, key := range []string{"aws_account_id", "account_id", "aws_account", "account"} {
		if val := strings.TrimSpace(vars[key]); val != "" && !strings.HasPrefix(strings.ToLower(val), "redacted:") {
			if acct := extractAccountToken(val); acct != "" {
				account = acct
				break
			}
			account = strings.ToLower(val)
			break
		}
	}
	if account == "" {
		if roleARN := strings.TrimSpace(vars["role_arn"]); roleARN != "" {
			account = extractAccountFromARN(roleARN)
		}
	}
	for _, raw := range []string{bucket, sourceKey, filePath} {
		if account != "" {
			break
		}
		account = extractAccountToken(raw)
	}

	for _, key := range []string{"environment", "env", "stage", "workspace", "aws_profile", "profile"} {
		if val := strings.TrimSpace(vars[key]); val != "" && !strings.HasPrefix(strings.ToLower(val), "redacted:") {
			if env := extractEnvironmentFromString(val); env != "" {
				environment = env
				break
			}
		}
	}
	for _, raw := range []string{bucket, sourceKey, filePath} {
		if environment != "" {
			break
		}
		environment = extractEnvironmentFromString(raw)
	}

	return account, environment
}

// CanonicalEnvironment normalizes a known environment alias (e.g. "production"
// -> "prod", "stg" -> "staging") or returns "" when unrecognized.
func CanonicalEnvironment(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "prod", "production", "prd":
		return "prod"
	case "qa":
		return "qa"
	case "staging", "stage", "stg":
		return "staging"
	case "dev", "development":
		return "dev"
	case "uat":
		return "uat"
	case "preprod", "pre-prod":
		return "preprod"
	case "nonprod", "non-prod":
		return "nonprod"
	case "sandbox", "sbx":
		return "sandbox"
	case "test", "testing":
		return "test"
	case "perf":
		return "perf"
	case "dr":
		return "dr"
	case "shared":
		return "shared"
	default:
		return ""
	}
}

func extractEnvironmentFromString(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if env := CanonicalEnvironment(trimmed); env != "" {
		return env
	}
	cleaned := cleanBackendConfigRelativePath(trimmed)
	base := pathpkg.Base(cleaned)
	lowerBase := strings.ToLower(base)
	for _, suffix := range []string{".tfvars.json", ".tfvars", ".tf.json", ".tf", ".hcl", ".tfstate"} {
		if strings.HasSuffix(lowerBase, suffix) {
			cleaned = cleaned[:len(cleaned)-len(suffix)]
			break
		}
	}
	tokens := splitContextTokens(cleaned)
	found := ""
	for _, tok := range tokens {
		env := CanonicalEnvironment(tok)
		if env == "" {
			continue
		}
		if found == "" {
			found = env
			continue
		}
		if found != env {
			return ""
		}
	}
	return found
}

func extractAccountFromARN(arn string) string {
	parts := strings.Split(strings.TrimSpace(arn), ":")
	if len(parts) < 5 || parts[0] != "arn" {
		return ""
	}
	if isTwelveDigits(parts[4]) {
		return parts[4]
	}
	return ""
}

func extractAccountToken(raw string) string {
	if acct := extractAccountFromARN(raw); acct != "" {
		return acct
	}
	found := ""
	for _, tok := range splitContextTokens(raw) {
		if !isTwelveDigits(tok) {
			continue
		}
		if found == "" {
			found = tok
			continue
		}
		if found != tok {
			return ""
		}
	}
	return found
}

func isTwelveDigits(s string) bool {
	if len(s) != 12 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func splitContextTokens(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == '/' || r == '-' || r == '_' || r == '.' || r == ':' || r == ' ' || r == '\t'
	})
}
