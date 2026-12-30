// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	pathpkg "path"
	"strings"
)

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
// file paths, and (at lowest precedence) collector instance identifiers
// ("collector_instance_id" / "instance_id"). Conflicting tokens inside one
// signal, or conflicting collector instance identifiers, fail closed to "".
func ExtractScopeContext(bucket, sourceKey, filePath string, vars map[string]string) (account, environment string) {
	if bucket == "" && sourceKey != "" {
		bucket = ParseS3BucketFromLocator(sourceKey)
	}

	for _, key := range []string{"aws_account_id", "account_id", "aws_account", "account"} {
		if val := strings.TrimSpace(vars[key]); val != "" && !isRedactedVarScalar(val) {
			if acct := extractAccountToken(val); acct != "" {
				account = acct
				break
			}
			account = strings.ToLower(val)
			break
		}
	}
	if account == "" {
		if roleARN := strings.TrimSpace(vars["role_arn"]); roleARN != "" && !isRedactedVarScalar(roleARN) {
			account = extractAccountFromARN(roleARN)
		}
	}
	for _, raw := range []string{bucket, sourceKey, filePath} {
		if account != "" {
			break
		}
		account = extractAccountToken(raw)
	}
	if account == "" {
		account = extractUniqueFromVars(vars, []string{"collector_instance_id", "instance_id"}, extractAccountToken)
	}

	for _, key := range []string{"environment", "env", "stage", "workspace", "aws_profile", "profile"} {
		if val := strings.TrimSpace(vars[key]); val != "" && !isRedactedVarScalar(val) {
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
	if environment == "" {
		environment = extractUniqueFromVars(vars, []string{"collector_instance_id", "instance_id"}, extractEnvironmentFromString)
	}

	return account, environment
}

func extractUniqueFromVars(vars map[string]string, keys []string, extract func(string) string) string {
	found := ""
	for _, key := range keys {
		val := strings.TrimSpace(vars[key])
		if val == "" || isRedactedVarScalar(val) {
			continue
		}
		got := extract(val)
		if got == "" {
			continue
		}
		if found != "" && found != got {
			return ""
		}
		found = got
	}
	return found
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
	case "preprod", "pre-prod", "pre_prod", "preproduction", "pre-production", "pre_production":
		return "preprod"
	case "nonprod", "non-prod", "non_prod", "nonproduction", "non-production", "non_production":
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
	for i := 0; i < len(tokens); i++ {
		tok := strings.ToLower(tokens[i])
		var env string
		if i+1 < len(tokens) {
			next := strings.ToLower(tokens[i+1])
			if (tok == "non" || tok == "pre") && (next == "prod" || next == "production" || next == "prd") {
				if tok == "non" {
					env = "nonprod"
				} else {
					env = "preprod"
				}
				i++
			}
		}
		if env == "" {
			env = CanonicalEnvironment(tok)
		}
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
