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
// and file paths. Conflicting tokens inside a single signal fail closed to "".
// Collector instance metadata ("collector_instance_id" / "instance_id") is
// intentionally excluded here because owner-side Terraform variable evaluation
// shares this helper; callers parsing ingestion_scopes.payload apply collector
// hints separately via ApplyCollectorInstanceHints.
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

	return account, environment
}

// ApplyCollectorInstanceHints fills missing (account, environment) scope hints
// from collector instance identifiers ("collector_instance_id", "instance_id")
// carried on ingestion_scopes.payload. This fallback assumes single-environment
// / single-account collector instances: redacted or token-free identifiers are
// skipped, any identifier carrying internal conflicting tokens or disagreeing
// across identifiers fails closed to "", and an extracted account or
// environment is applied only when the companion dimension does not contradict
// or conflict with a higher-precedence resolved hint.
func ApplyCollectorInstanceHints(account, environment string, instanceIDs ...string) (string, string) {
	origAccount := strings.TrimSpace(account)
	origEnv := strings.TrimSpace(environment)
	if origAccount != "" && origEnv != "" {
		return origAccount, origEnv
	}

	idAcct, acctConflict := extractUniqueCollectorToken(instanceIDs, extractAccountTokenStatus)
	idEnv, envConflict := extractUniqueCollectorToken(instanceIDs, extractEnvironmentTokenStatus)

	outAccount := origAccount
	if outAccount == "" && !acctConflict && idAcct != "" {
		if origEnv == "" || (!envConflict && (idEnv == "" || idEnv == origEnv)) {
			outAccount = idAcct
		}
	}

	outEnv := origEnv
	if outEnv == "" && !envConflict && idEnv != "" {
		if origAccount == "" || (!acctConflict && (idAcct == "" || strings.EqualFold(idAcct, origAccount))) {
			outEnv = idEnv
		}
	}

	return outAccount, outEnv
}

func extractUniqueCollectorToken(instanceIDs []string, extract func(string) (string, bool)) (string, bool) {
	found := ""
	for _, raw := range instanceIDs {
		val := strings.TrimSpace(raw)
		if val == "" || isRedactedVarScalar(val) {
			continue
		}
		got, conflict := extract(val)
		if conflict {
			return "", true
		}
		if got == "" {
			continue
		}
		if found != "" && found != got {
			return "", true
		}
		found = got
	}
	return found, false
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
	env, _ := extractEnvironmentTokenStatus(raw)
	return env
}

func extractEnvironmentTokenStatus(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if env := CanonicalEnvironment(trimmed); env != "" {
		return env, false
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
			return "", true
		}
	}
	return found, false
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
	acct, _ := extractAccountTokenStatus(raw)
	return acct
}

func extractAccountTokenStatus(raw string) (string, bool) {
	if acct := extractAccountFromARN(raw); acct != "" {
		return acct, false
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
			return "", true
		}
	}
	return found, false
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
