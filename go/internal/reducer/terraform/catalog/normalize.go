// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"math"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
)

const (
	defaultProviderRegistryHost = "registry.terraform.io"
	maxVersionComponentDigits   = 9
)

var (
	placeholderPattern     = regexp.MustCompile(`\$\{|\$[A-Za-z_]|\{\{`)
	operatorSpacePattern   = regexp.MustCompile(`(<=|>=|!=|~=|~>|==|<|>|=|\^|~)\s+`)
	registryModulePattern  = regexp.MustCompile(`^[a-z0-9._-]+/[a-z0-9._-]+/[a-z0-9._-]+(?://.*)?$`)
	privateRegistryPattern = regexp.MustCompile(`^[a-z0-9.-]+\.[a-z]{2,}/[a-z0-9._-]+/[a-z0-9._-]+/[a-z0-9._-]+(?://.*)?$`)
	stateProviderAddrRe    = regexp.MustCompile(`provider\["([^"]+)"\]`)
)

// VersionSpec holds the normalized semver classification for one raw version
// or constraint string. Ranges and unresolved specs always keep Major, Minor,
// and Patch nil so version_below / major_below never misclassify them.
type VersionSpec struct {
	SpecKind   string
	Major      *int
	Minor      *int
	Patch      *int
	RangeLower string
	RangeUpper string
}

// ClassifyVersion classifies one Terraform provider or module version string
// into exact, partial, range, or unresolved, mirroring runtime/declaration.
func ClassifyVersion(raw string) VersionSpec {
	s := strings.TrimSpace(raw)
	if s == "" || placeholderPattern.MatchString(s) {
		return VersionSpec{SpecKind: terraformcatalog.SpecKindUnresolved}
	}
	if rest, ok := singleEqualsPin(s); ok {
		if v, ok := parseNumericVersion(rest); ok {
			return numericToSpec(v)
		}
		return VersionSpec{SpecKind: terraformcatalog.SpecKindUnresolved}
	}
	if isRangeConstraint(s) {
		if spec, ok := parseRangeConstraint(s); ok {
			return spec
		}
		return VersionSpec{SpecKind: terraformcatalog.SpecKindUnresolved}
	}
	if v, ok := parseNumericVersion(s); ok {
		return numericToSpec(v)
	}
	return VersionSpec{SpecKind: terraformcatalog.SpecKindUnresolved}
}

type parsedVersion struct {
	major, minor, patch *int
	components          int
	wildcard            bool
}

func numericToSpec(v parsedVersion) VersionSpec {
	kind := terraformcatalog.SpecKindPartial
	if v.components >= 3 && !v.wildcard {
		kind = terraformcatalog.SpecKindExact
	}
	return VersionSpec{
		SpecKind: kind,
		Major:    v.major,
		Minor:    v.minor,
		Patch:    v.patch,
	}
}

func singleEqualsPin(s string) (string, bool) {
	var rest string
	switch {
	case strings.HasPrefix(s, "=="):
		rest = s[2:]
	case strings.HasPrefix(s, "="):
		rest = s[1:]
	default:
		return "", false
	}
	rest = strings.TrimLeft(rest, " \t")
	if rest == "" || strings.ContainsAny(rest, " \t,") {
		return "", false
	}
	return rest, true
}

func parseNumericVersion(s string) (parsedVersion, bool) {
	s = strings.TrimSpace(s)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	if s == "" {
		return parsedVersion{}, false
	}
	var v parsedVersion
	rest := s
	slots := []**int{&v.major, &v.minor, &v.patch}
	for i := 0; ; i++ {
		if rest == "" {
			break
		}
		if i > 0 {
			if rest[0] != '.' {
				break
			}
			rest = rest[1:]
		}
		if rest != "" && (rest[0] == 'x' || rest[0] == 'X' || rest[0] == '*') {
			if i == 0 {
				return parsedVersion{}, false
			}
			v.wildcard = true
			rest = rest[1:]
			continue
		}
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end == 0 {
			if i == 0 {
				return parsedVersion{}, false
			}
			rest = "." + rest
			break
		}
		if end > maxVersionComponentDigits {
			return parsedVersion{}, false
		}
		n, err := strconv.Atoi(rest[:end])
		if err != nil || n < 0 || n > math.MaxInt32 {
			return parsedVersion{}, false
		}
		if i < len(slots) {
			val := n
			*slots[i] = &val
		}
		v.components++
		rest = rest[end:]
	}
	if v.major == nil {
		return parsedVersion{}, false
	}
	if rest != "" && !validVersionTail(rest, v.components, v.wildcard) {
		return parsedVersion{}, false
	}
	return v, true
}

func validVersionTail(tail string, components int, wildcard bool) bool {
	if wildcard || components < 2 || len(tail) < 2 {
		return false
	}
	if tail[0] != '-' && tail[0] != '+' {
		return false
	}
	for i := 1; i < len(tail); i++ {
		c := tail[i]
		isValid := (c >= '0' && c <= '9') ||
			(c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			c == '.' || c == '-' || c == '+' || c == '_'
		if !isValid {
			return false
		}
	}
	return true
}

func isRangeConstraint(s string) bool {
	if s == "" {
		return false
	}
	if strings.Contains(s, "||") {
		return true
	}
	switch s[0] {
	case '<', '>', '~', '^', '!':
		return true
	}
	if strings.ContainsAny(s, " ,") {
		return strings.ContainsAny(s, "<>~^=!")
	}
	return false
}

func parseRangeConstraint(s string) (VersionSpec, bool) {
	joined := operatorSpacePattern.ReplaceAllString(strings.TrimSpace(s), "$1")
	tokens := strings.FieldsFunc(joined, func(r rune) bool {
		return r == ' ' || r == ',' || r == '\t'
	})
	var lower, upper string
	foundNumeric := false
	for _, tok := range tokens {
		if tok == "||" {
			continue
		}
		op, rest := splitVersionOperator(tok)
		if _, ok := parseNumericVersion(rest); !ok {
			continue
		}
		foundNumeric = true
		switch op {
		case ">=", ">", "~>", "~=", "~", "^":
			if lower == "" {
				lower = tok
			}
		case "<=", "<":
			if upper == "" {
				upper = tok
			}
		case "=", "==":
			if lower == "" {
				lower = tok
			}
			if upper == "" {
				upper = tok
			}
		}
	}
	if !foundNumeric {
		return VersionSpec{}, false
	}
	return VersionSpec{
		SpecKind:   terraformcatalog.SpecKindRange,
		RangeLower: lower,
		RangeUpper: upper,
	}, true
}

func splitVersionOperator(tok string) (op, rest string) {
	for _, prefix := range []string{"<=", ">=", "!=", "~>", "~=", "==", "<", ">", "=", "^", "~"} {
		if strings.HasPrefix(tok, prefix) {
			return prefix, tok[len(prefix):]
		}
	}
	return "", tok
}

// NormalizeProviderSource canonicalizes a Terraform provider source address to
// lowercase <hostname>/<namespace>/<type>, defaulting missing hostname to
// registry.terraform.io and bare provider names to hashicorp/<name>.
func NormalizeProviderSource(raw, fallbackName string) string {
	s := strings.TrimSpace(raw)
	if m := stateProviderAddrRe.FindStringSubmatch(s); len(m) == 2 {
		s = strings.TrimSpace(m[1])
	}
	s = strings.Trim(s, `"`)
	if s == "" {
		s = strings.TrimSpace(fallbackName)
	}
	if s == "" {
		return ""
	}
	s = strings.ToLower(strings.Trim(s, "/"))
	parts := strings.Split(s, "/")
	switch len(parts) {
	case 1:
		return defaultProviderRegistryHost + "/hashicorp/" + parts[0]
	case 2:
		return defaultProviderRegistryHost + "/" + parts[0] + "/" + parts[1]
	default:
		return strings.Join(parts, "/")
	}
}

// ProviderLocalName returns the local provider name, falling back to the final
// segment of the normalized provider source.
func ProviderLocalName(rawName, normalizedSource string) string {
	name := strings.TrimSpace(rawName)
	if name != "" && !strings.Contains(name, "/") {
		return strings.ToLower(name)
	}
	if normalizedSource != "" {
		parts := strings.Split(normalizedSource, "/")
		if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
			return last
		}
	}
	return strings.ToLower(name)
}

// ClassifyModuleSource classifies a Terraform/Terragrunt module source into
// registry, git, or local, returns its canonical normalized_source, and
// extracts any literal ?ref=<value> pin on git URLs or ?version=<value> pin on
// registry / Terragrunt tfr:/// sources. Unresolved template or interpolation
// expressions in the source path, host, userinfo, or subdir are rejected with
// empty results; unresolved interpolations in ?ref= or ?version= pins are
// cleared so callers keep the clean module source with an unresolved version.
func ClassifyModuleSource(raw string) (normalized string, sourceKind string, versionRef string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", ""
	}
	if remainder, fromHelper, ok := localModuleSourceRemainder(trimmed); ok {
		if placeholderPattern.MatchString(remainder) {
			return "", "", ""
		}
		if fromHelper {
			return normalizeHelperLocalModuleSource(remainder), terraformcatalog.ModuleSourceKindLocal, ""
		}
		return normalizeLocalModuleSource(trimmed), terraformcatalog.ModuleSourceKindLocal, ""
	}
	if isGitModuleSource(trimmed) {
		beforeQ, _, _ := strings.Cut(trimmed, "?")
		if placeholderPattern.MatchString(beforeQ) {
			return "", "", ""
		}
		norm, ref := normalizeGitModuleSource(trimmed)
		if norm == "" || placeholderPattern.MatchString(norm) {
			return "", "", ""
		}
		if placeholderPattern.MatchString(ref) {
			ref = ""
		}
		return norm, terraformcatalog.ModuleSourceKindGit, ref
	}
	if isRegistryModuleSource(trimmed) {
		beforeQ, _, _ := strings.Cut(trimmed, "?")
		if placeholderPattern.MatchString(beforeQ) {
			return "", "", ""
		}
		norm, ver := normalizeRegistryModuleSource(trimmed)
		if norm == "" || placeholderPattern.MatchString(norm) {
			return "", "", ""
		}
		if placeholderPattern.MatchString(ver) {
			ver = ""
		}
		return norm, terraformcatalog.ModuleSourceKindRegistry, ver
	}
	if placeholderPattern.MatchString(trimmed) {
		return "", "", ""
	}
	return trimmed, terraformcatalog.ModuleSourceKindLocal, ""
}

// sanitizeModuleSource returns a persisted source string free of unresolved
// interpolation tokens. Clean raw sources are preserved verbatim; sources whose
// query string or local path helper contained an interpolation are normalized
// to their clean base plus any literal version/ref pin.
func sanitizeModuleSource(raw, normalized, sourceKind, versionRef string) string {
	trimmed := strings.TrimSpace(raw)
	if !placeholderPattern.MatchString(trimmed) {
		return trimmed
	}
	switch sourceKind {
	case terraformcatalog.ModuleSourceKindLocal:
		return normalized
	case terraformcatalog.ModuleSourceKindGit:
		beforeQ, _, _ := strings.Cut(trimmed, "?")
		if versionRef != "" && !placeholderPattern.MatchString(versionRef) {
			return beforeQ + "?ref=" + versionRef
		}
		return beforeQ
	case terraformcatalog.ModuleSourceKindRegistry:
		beforeQ, _, _ := strings.Cut(trimmed, "?")
		if versionRef != "" && !placeholderPattern.MatchString(versionRef) {
			return beforeQ + "?version=" + versionRef
		}
		return beforeQ
	default:
		return normalized
	}
}

func localModuleSourceRemainder(s string) (remainder string, fromHelper bool, ok bool) {
	if strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "/") {
		return s, false, true
	}
	for _, helper := range []string{
		"${path.module}",
		"${path.root}",
		"${get_repo_root()}",
		"${get_parent_terragrunt_dir()}",
		"${get_terragrunt_dir()}",
		"${path_relative_to_include()}",
	} {
		if strings.HasPrefix(s, helper) {
			return s[len(helper):], true, true
		}
	}
	return "", false, false
}

func normalizeHelperLocalModuleSource(remainder string) string {
	rel := strings.TrimLeft(strings.TrimSpace(remainder), "/")
	if rel == "" {
		return "."
	}
	if strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "./") {
		return normalizeLocalModuleSource(rel)
	}
	return normalizeLocalModuleSource("./" + rel)
}

func normalizeLocalModuleSource(s string) string {
	cleaned := strings.TrimRight(strings.TrimSpace(s), "/")
	if cleaned == "" {
		return "."
	}
	if strings.HasPrefix(cleaned, "./") {
		rest := path.Clean(strings.TrimPrefix(cleaned, "./"))
		if rest == "." {
			return "./"
		}
		return "./" + rest
	}
	if strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return path.Clean(cleaned)
	}
	return cleaned
}

func isGitModuleSource(s string) bool {
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "git::") ||
		strings.HasPrefix(lower, "git@") ||
		strings.HasPrefix(lower, "ssh://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "hg::") ||
		strings.HasPrefix(lower, "github.com/") ||
		strings.HasPrefix(lower, "gitlab.com/") ||
		strings.HasPrefix(lower, "bitbucket.org/") {
		return true
	}
	base, _, _ := strings.Cut(lower, "?")
	base, _, _ = strings.Cut(base, "//")
	return strings.HasSuffix(base, ".git")
}

func normalizeGitModuleSource(raw string) (string, string) {
	s := strings.TrimSpace(raw)
	lowerPrefix := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lowerPrefix, "git::"):
		s = s[len("git::"):]
	case strings.HasPrefix(lowerPrefix, "hg::"):
		s = s[len("hg::"):]
	}

	var ref string
	if beforeQ, query, hasQ := strings.Cut(s, "?"); hasQ {
		s = beforeQ
		if vals, err := url.ParseQuery(query); err == nil {
			ref = strings.TrimSpace(vals.Get("ref"))
		}
	}

	var subdir string
	if idx := findTerraformSubdirIndex(s); idx >= 0 {
		subdir = strings.Trim(s[idx+2:], "/")
		s = s[:idx]
	}

	s = strings.TrimSpace(s)
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "https://"):
		s = s[len("https://"):]
	case strings.HasPrefix(lower, "http://"):
		s = s[len("http://"):]
	case strings.HasPrefix(lower, "ssh://"):
		s = s[len("ssh://"):]
	}
	if strings.HasPrefix(strings.ToLower(s), "git@") {
		s = s[len("git@"):]
		if host, repoPath, ok := strings.Cut(s, ":"); ok {
			s = host + "/" + strings.TrimLeft(repoPath, "/")
		}
	}
	if atIdx := strings.Index(s, "@"); atIdx >= 0 {
		if slashIdx := strings.Index(s, "/"); slashIdx < 0 || atIdx < slashIdx {
			s = s[atIdx+1:]
		}
	}

	s = strings.TrimRight(s, "/")
	if strings.HasSuffix(strings.ToLower(s), ".git") {
		s = s[:len(s)-4]
	}
	s = strings.ToLower(s)
	if subdir != "" {
		return s + "//" + subdir, ref
	}
	return s, ref
}

func findTerraformSubdirIndex(s string) int {
	start := 0
	if schemeIdx := strings.Index(s, "://"); schemeIdx >= 0 {
		start = schemeIdx + 3
	}
	if idx := strings.Index(s[start:], "//"); idx >= 0 {
		return start + idx
	}
	return -1
}

func isRegistryModuleSource(s string) bool {
	lower := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(lower, "tfr:///") {
		return true
	}
	base, _, _ := strings.Cut(lower, "?")
	return registryModulePattern.MatchString(base) || privateRegistryPattern.MatchString(base)
}

func normalizeRegistryModuleSource(raw string) (string, string) {
	s := strings.TrimSpace(raw)
	var version string
	if beforeQ, query, hasQ := strings.Cut(s, "?"); hasQ {
		s = beforeQ
		if vals, err := url.ParseQuery(query); err == nil {
			version = strings.TrimSpace(vals.Get("version"))
		}
	}
	lower := strings.ToLower(s)
	lower = strings.TrimPrefix(lower, "tfr:///")
	lower = strings.TrimPrefix(lower, defaultProviderRegistryHost+"/")
	return strings.TrimRight(lower, "/"), version
}
