// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"path"
	"strings"
)

// genericTerraformLocalDirTokens are single directory tokens too generic to
// identify an external repository in a Terraform/Terragrunt module reference
// (extending genericScopedAliasTokens from catalog_matcher.go). Short cloud
// resource names are listed explicitly alongside >=4-char directory names as
// defense-in-depth over the scoped length floor.
var genericTerraformLocalDirTokens = map[string]struct{}{
	"account":        {},
	"accounts":       {},
	"acm":            {},
	"alb":            {},
	"api":            {},
	"app":            {},
	"bucket":         {},
	"buckets":        {},
	"cdn":            {},
	"cloudfront":     {},
	"cluster":        {},
	"clusters":       {},
	"compute":        {},
	"core":           {},
	"data":           {},
	"database":       {},
	"databases":      {},
	"dev":            {},
	"dns":            {},
	"dynamodb":       {},
	"ebs":            {},
	"ec2":            {},
	"ecr":            {},
	"ecs":            {},
	"efs":            {},
	"eks":            {},
	"elb":            {},
	"emr":            {},
	"env":            {},
	"environments":   {},
	"envs":           {},
	"global":         {},
	"iam":            {},
	"iam-policy":     {},
	"iam-role":       {},
	"iam_policy":     {},
	"iam_role":       {},
	"infra":          {},
	"infrastructure": {},
	"kms":            {},
	"lambda":         {},
	"local-modules":  {},
	"logging":        {},
	"module":         {},
	"modules":        {},
	"monitoring":     {},
	"msk":            {},
	"nat":            {},
	"network":        {},
	"networking":     {},
	"nlb":            {},
	"ops":            {},
	"policies":       {},
	"policy":         {},
	"qa":             {},
	"queue":          {},
	"queues":         {},
	"rds":            {},
	"region":         {},
	"regions":        {},
	"role":           {},
	"roles":          {},
	"route53":        {},
	"s3":             {},
	"s3-bucket":      {},
	"s3_bucket":      {},
	"secrets":        {},
	"security":       {},
	"ses":            {},
	"shared":         {},
	"sns":            {},
	"sqs":            {},
	"ssm":            {},
	"stack":          {},
	"stacks":         {},
	"state":          {},
	"states":         {},
	"stg":            {},
	"storage":        {},
	"subnet":         {},
	"subnets":        {},
	"table":          {},
	"tables":         {},
	"terraform":      {},
	"terragrunt":     {},
	"tgw":            {},
	"topic":          {},
	"topics":         {},
	"vpc":            {},
	"vpn":            {},
	"waf":            {},
	"web":            {},
	"wrapper":        {},
	"wrappers":       {},
}

func isGenericOrShortTerraformToken(token string) bool {
	if len(token) < 4 {
		return true
	}
	if _, generic := genericScopedAliasTokens[token]; generic {
		return true
	}
	_, generic := genericTerraformLocalDirTokens[token]
	return generic
}

func isPrivateTerraformRegistryModuleSource(source string) bool {
	_, ok := privateTerraformRegistryProvider(source)
	return ok
}

func privateTerraformRegistryProvider(source string) (string, bool) {
	normalized := normalizeTerraformModuleSource(source)
	if normalized == "" || strings.HasPrefix(normalized, "tfr:///") {
		return "", false
	}
	if isSameRepoTerraformPath(normalized) || isParentRelativeTerraformPath(normalized) {
		return "", false
	}
	if strings.Contains(normalized, "://") || strings.HasPrefix(normalized, "git::") || strings.HasPrefix(normalized, "git@") {
		return "", false
	}

	segments := strings.Split(normalized, "/")
	if len(segments) < 4 {
		return "", false
	}
	host := segments[0]
	if !strings.Contains(host, ".") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return "", false
	}
	switch host {
	case "github.com", "gitlab.com", "bitbucket.org":
		return "", false
	}

	moduleName := strings.TrimSpace(segments[len(segments)-2])
	provider := strings.TrimSpace(segments[len(segments)-1])
	if moduleName == "" || provider == "" {
		return "", false
	}

	return provider, true
}

func normalizeTerraformModuleSource(source string) string {
	normalized := strings.ToLower(strings.TrimSpace(source))
	if normalized == "" {
		return ""
	}
	if idx := strings.IndexAny(normalized, "?#"); idx >= 0 {
		normalized = normalized[:idx]
	}
	if idx := findTerraformModuleSubdirIndex(normalized); idx >= 0 {
		normalized = normalized[:idx]
	}
	normalized = strings.TrimSpace(normalized)
	if len(normalized) > 1 {
		normalized = strings.TrimRight(normalized, "/")
	}
	return normalized
}

func findTerraformModuleSubdirIndex(s string) int {
	start := 0
	if schemeIdx := strings.Index(s, "://"); schemeIdx >= 0 {
		start = schemeIdx + 3
	}
	if idx := strings.Index(s[start:], "//"); idx >= 0 && start+idx > 0 {
		return start + idx
	}
	return -1
}

func isRemoteGitTerraformModuleSource(normalized string) bool {
	return strings.HasPrefix(normalized, "git::") ||
		strings.HasPrefix(normalized, "hg::") ||
		strings.HasPrefix(normalized, "git@") ||
		strings.HasPrefix(normalized, "ssh://") ||
		strings.HasPrefix(normalized, "https://") ||
		strings.HasPrefix(normalized, "http://") ||
		strings.HasPrefix(normalized, "github.com/") ||
		strings.HasPrefix(normalized, "gitlab.com/") ||
		strings.HasPrefix(normalized, "bitbucket.org/")
}

func isSameRepoTerraformPath(normalized string) bool {
	if normalized == "." || strings.HasPrefix(normalized, "/") {
		return true
	}
	if strings.HasPrefix(normalized, "./") {
		cleaned := path.Clean(normalized)
		return cleaned != ".." && !strings.HasPrefix(cleaned, "../")
	}
	return false
}

func isParentRelativeTerraformPath(normalized string) bool {
	if strings.HasPrefix(normalized, "../") {
		return true
	}
	if strings.HasPrefix(normalized, "./") {
		cleaned := path.Clean(normalized)
		return strings.HasPrefix(cleaned, "../")
	}
	return false
}

func normalizeGitTerraformModuleMatchTarget(normalized string) string {
	s := normalized
	switch {
	case strings.HasPrefix(s, "git::"):
		s = s[len("git::"):]
	case strings.HasPrefix(s, "hg::"):
		s = s[len("hg::"):]
	}
	hasScheme := false
	switch {
	case strings.HasPrefix(s, "https://"):
		s = s[len("https://"):]
		hasScheme = true
	case strings.HasPrefix(s, "http://"):
		s = s[len("http://"):]
		hasScheme = true
	case strings.HasPrefix(s, "ssh://"):
		s = s[len("ssh://"):]
		hasScheme = true
	}
	if hasScheme {
		authority := s
		if slashIdx := strings.Index(s, "/"); slashIdx >= 0 {
			authority = s[:slashIdx]
		}
		if atIdx := strings.LastIndex(authority, "@"); atIdx >= 0 {
			s = s[atIdx+1:]
		}
	} else if atIdx := strings.Index(s, "@"); atIdx >= 0 {
		slashIdx := strings.Index(s, "/")
		colonIdx := strings.Index(s, ":")
		if (slashIdx < 0 || atIdx < slashIdx) && (colonIdx < 0 || atIdx < colonIdx) {
			s = s[atIdx+1:]
		}
	}
	if colonIdx := strings.Index(s, ":"); colonIdx >= 0 {
		slashIdx := strings.Index(s, "/")
		if slashIdx < 0 || colonIdx < slashIdx {
			host := s[:colonIdx]
			rest := s[colonIdx+1:]
			if hasScheme && slashIdx >= 0 && isAllDigits(s[colonIdx+1:slashIdx]) {
				s = host + s[slashIdx:]
			} else {
				s = host + "/" + strings.TrimLeft(rest, "/")
			}
		}
	}
	s = strings.TrimRight(s, "/")
	s = strings.TrimSuffix(s, ".git")
	return strings.TrimSpace(s)
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// hasUnresolvedTerraformPlaceholder matches the same unresolved template forms
// as catalog.placeholderPattern (${...}, {{...}}, and bare $IDENT) so evidence
// discovery and module catalog projection reject the same placeholder sources.
func hasUnresolvedTerraformPlaceholder(s string) bool {
	if strings.Contains(s, "${") || strings.Contains(s, "{{") {
		return true
	}
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '$' {
			next := s[i+1]
			if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') || next == '_' {
				return true
			}
		}
	}
	return false
}

func matchTerraformModuleSource(
	sourceRepoID, rawSource, filePath string,
	evidenceKind EvidenceKind,
	relType RelationshipType,
	confidence float64,
	rationale, extractor string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	extraDetails map[string]any,
) []EvidenceFact {
	if matcher == nil || strings.TrimSpace(rawSource) == "" {
		return nil
	}
	normalized := normalizeTerraformModuleSource(rawSource)
	if normalized == "" ||
		hasUnresolvedTerraformPlaceholder(normalized) ||
		isSameRepoTerraformPath(normalized) {
		return nil
	}

	var matches []catalogMatch
	switch {
	case isRemoteGitTerraformModuleSource(normalized):
		repoURL := normalizeGitTerraformModuleMatchTarget(normalized)
		matches = filterTerraformGitModuleMatches(repoURL, matcher.match(repoURL, sourceRepoID), matcher)
	case isPrivateTerraformRegistryModuleSource(normalized):
		matches = filterTerraformPrivateRegistryMatches(normalized, matcher.match(normalized, sourceRepoID), matcher)
	default:
		matches = filterTerraformLocalPathMatches(normalized, filePath, matcher.match(normalized, sourceRepoID), matcher)
	}

	var evidence []EvidenceFact
	for _, match := range matches {
		entry := match.entry
		key := evidenceKey{
			EvidenceKind: evidenceKind,
			SourceRepoID: sourceRepoID,
			TargetRepoID: entry.RepoID,
			Path:         filePath,
			MatchedValue: rawSource,
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		details := map[string]any{
			"path":          filePath,
			"matched_alias": match.alias,
			"matched_value": rawSource,
			"extractor":     extractor,
		}
		for k, v := range extraDetails {
			details[k] = v
		}
		evidence = append(evidence, EvidenceFact{
			EvidenceKind:     evidenceKind,
			RelationshipType: relType,
			SourceRepoID:     sourceRepoID,
			TargetRepoID:     entry.RepoID,
			Confidence:       confidence,
			Rationale:        rationale,
			Details:          details,
		})
	}
	return evidence
}

func filterTerraformGitModuleMatches(repoURL string, matches []catalogMatch, matcher *catalogMatcher) []catalogMatch {
	if len(matches) == 0 {
		return nil
	}
	urlTokens := catalogMatchTokens(repoURL)
	if len(urlTokens) == 0 {
		return nil
	}

	type scoredMatch struct {
		match       catalogMatch
		aliasTokens []string
		tokenLen    int
	}
	bestLen := 0
	scored := make([]scoredMatch, 0, len(matches))
	for _, match := range matches {
		aliasTokens := catalogMatchTokens(match.alias)
		if !hasTokenSuffix(urlTokens, aliasTokens) {
			continue
		}
		if len(aliasTokens) > bestLen {
			bestLen = len(aliasTokens)
		}
		scored = append(scored, scoredMatch{match: match, aliasTokens: aliasTokens, tokenLen: len(aliasTokens)})
	}
	if len(scored) == 0 {
		return nil
	}

	filtered := make([]scoredMatch, 0, len(scored))
	for _, item := range scored {
		if item.tokenLen == bestLen {
			filtered = append(filtered, item)
		}
	}
	if len(filtered) != 1 {
		return nil
	}
	winner := filtered[0]
	if aliasOwnerCount(matcher, winner.aliasTokens) != 1 {
		return nil
	}
	if bestLen == 1 {
		if isGenericOrShortTerraformToken(winner.aliasTokens[0]) {
			return nil
		}
		if len(urlTokens) >= 2 && entryHasConflictingQualifiedAlias(winner.match.entry, winner.aliasTokens[0], urlTokens) {
			return nil
		}
	}

	result := make([]catalogMatch, 0, len(filtered))
	for _, item := range filtered {
		result = append(result, item.match)
	}
	return result
}

// filterTerraformPrivateRegistryMatches keeps only an unambiguous
// private-registry winner: provider monorepo aliases
// (`terraform-modules-<provider>`, `terraform-module-<provider>`) or a unique,
// non-generic, non-conflicting repository alias. Bare short/generic aliases
// (such as `s3` or `iam`) are rejected before checking uniqueness so they
// neither emit false edges nor shadow a valid provider monorepo match.
func filterTerraformPrivateRegistryMatches(normalized string, matches []catalogMatch, matcher *catalogMatcher) []catalogMatch {
	if len(matches) == 0 {
		return nil
	}
	provider, _ := privateTerraformRegistryProvider(normalized)
	segments := strings.Split(normalized, "/")
	var prefixTokens []string
	if len(segments) >= 2 {
		prefixTokens = catalogMatchTokens(strings.Join(segments[:len(segments)-1], "/"))
	}

	filtered := make([]catalogMatch, 0, len(matches))
	for _, match := range matches {
		aliasTokens := catalogMatchTokens(match.alias)
		if aliasOwnerCount(matcher, aliasTokens) != 1 {
			continue
		}
		if len(aliasTokens) == 1 {
			token := aliasTokens[0]
			isProviderMonorepo := provider != "" && (token == "terraform-modules-"+provider || token == "terraform-module-"+provider)
			if !isProviderMonorepo {
				if isGenericOrShortTerraformToken(token) {
					continue
				}
				if len(prefixTokens) >= 2 && entryHasConflictingQualifiedAlias(match.entry, token, prefixTokens) {
					continue
				}
			}
		}
		filtered = append(filtered, match)
	}
	if len(filtered) != 1 {
		return nil
	}
	return filtered
}

func entryHasConflictingQualifiedAlias(entry CatalogEntry, repoToken string, urlTokens []string) bool {
	for _, alias := range entry.Aliases {
		tokens := catalogMatchTokens(alias)
		if len(tokens) < 2 || tokens[len(tokens)-1] != repoToken {
			continue
		}
		if !hasTokenSuffix(urlTokens, tokens) {
			return true
		}
	}
	return false
}

func filterTerraformLocalPathMatches(normalized, filePath string, matches []catalogMatch, matcher *catalogMatcher) []catalogMatch {
	if len(matches) == 0 {
		return nil
	}
	filtered := make([]catalogMatch, 0, len(matches))
	for _, match := range matches {
		if !scopedMatchAccepted(normalized, match, matcher) {
			continue
		}
		aliasTokens := catalogMatchTokens(match.alias)
		if aliasOwnerCount(matcher, aliasTokens) != 1 {
			continue
		}
		if len(aliasTokens) == 1 {
			if isGenericOrShortTerraformToken(aliasTokens[0]) {
				continue
			}
			if parentRelativeBareDirTokenMatch(normalized, filePath, aliasTokens[0]) {
				continue
			}
		}
		filtered = append(filtered, match)
	}
	if len(filtered) != 1 {
		return nil
	}
	return filtered
}

// parentRelativeBareDirTokenMatch reports whether a local Terraform/Terragrunt
// path matched only because a bare single-token alias names a non-authoritative
// directory segment (#13585, #13678).
//
// Three shapes exist:
//  1. Multi-level escape (`main.tf` -> `../../foo/payment-api`): resolving
//     normalized against filePath's directory climbs two or more levels above
//     the calling repository root (`../../...`). Bare single-token matches are
//     always rejected.
//  2. Exact one-level sibling-repo escape (`terragrunt.hcl` ->
//     `../payments-service/modules/app`, or `envs/prod/terragrunt.hcl` ->
//     `../../../payments-service/modules/app`): resolving normalized against
//     filePath's directory climbs exactly one level above the calling
//     repository root (`../<sibling>/...`). Only the leading sibling directory
//     immediately after `../` may match a bare single-token alias; deeper
//     segments inside that sibling directory (including its final segment) are
//     rejected.
//  3. Repo-internal paths (`envs/prod/main.tf` -> `../../local-modules/payment-api`,
//     or helper-derived `modules/v1.2.3/s3bucket/bucket/default`): only the
//     final segment may match a bare single-token alias; intermediate directory
//     segments are layout coincidence, not cross-repo references.
func parentRelativeBareDirTokenMatch(normalized, filePath, token string) bool {
	cleanedSource := path.Clean(normalized)
	if isParentRelativeTerraformPath(normalized) {
		cleanedFile := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(filePath), "\\", "/"), "/")
		cleanedFile = path.Clean(cleanedFile)
		hasKnownFile := cleanedFile != "" && cleanedFile != "." && cleanedFile != ".." && !strings.HasPrefix(cleanedFile, "../")
		dir := "."
		if hasKnownFile {
			dir = path.Dir(cleanedFile)
		}
		resolved := path.Clean(path.Join(dir, cleanedSource))
		if resolved == "" || resolved == "." || resolved == ".." {
			return true
		}
		if strings.HasPrefix(resolved, "../../") {
			return true
		}
		if strings.HasPrefix(resolved, "../") {
			if !hasKnownFile {
				return true
			}
			siblingSegments := scopedPathSegments(strings.TrimPrefix(resolved, "../"))
			return len(siblingSegments) == 0 || siblingSegments[0] != token
		}
	}
	segments := scopedPathSegments(cleanedSource)
	return len(segments) == 0 || segments[len(segments)-1] != token
}

func hasTokenSuffix(haystack, suffix []string) bool {
	if len(suffix) == 0 || len(suffix) > len(haystack) {
		return false
	}
	return equalTokens(haystack[len(haystack)-len(suffix):], suffix)
}
