// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/content"
	tfstatebackend "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

// ExternalModuleCall preserves metadata for a non-repo-local Terraform
// module call (`external_registry`, `external_git`, `external_archive`, or
// `cross_repo_local`) discovered from `parsed_file_data.terraform_modules`
// facts for a sealed config commit so state resources with module-prefixed
// addresses (e.g. `module.app.aws_autoscaling_group.this`) can bridge to
// their owning `:TerraformModule` node via `APPLIED_FROM_MODULE` without
// guessing across ambiguous duplicate declarations.
type ExternalModuleCall struct {
	ModuleAddress  string
	ModuleSource   string
	Classification string
	OwningRepoID   string
	ModuleUID      string
	SourceFilePath string
	Ambiguous      bool
}

func (l PostgresDriftEvidenceLoader) loadModuleCallEntries(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]moduleCallEntry, error) {
	if l.DB == nil {
		return nil, fmt.Errorf("tfstate drift loader database is required")
	}
	rows, err := l.DB.QueryContext(ctx, listModuleCallsForCommitQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("list config terraform_modules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var entries []moduleCallEntry
	for rows.Next() {
		var raw []byte
		var relativePath string
		if err := rows.Scan(&raw, &relativePath); err != nil {
			return nil, fmt.Errorf("scan config terraform_modules: %w", err)
		}
		decoded, err := decodeJSONArray(raw, "terraform_modules")
		if err != nil {
			return nil, err
		}
		entries = append(entries, moduleCallEntriesFromDecodedWithFileRelativePath(decoded, relativePath)...)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate config terraform_modules: %w", err)
	}
	return entries, nil
}

// LoadExternalModuleCalls returns external module calls for anchor's config
// snapshot, scoped to the anchor backend's stack directory when known.
func (l PostgresDriftEvidenceLoader) LoadExternalModuleCalls(ctx context.Context, anchor tfstatebackend.CommitAnchor) ([]ExternalModuleCall, error) {
	return l.LoadExternalModuleCallsForStack(ctx, anchor)
}

// LoadExternalModuleCallsForStack is LoadExternalModuleCalls with explicit stack scoping.
func (l PostgresDriftEvidenceLoader) LoadExternalModuleCallsForStack(ctx context.Context, anchor tfstatebackend.CommitAnchor) ([]ExternalModuleCall, error) {
	if strings.TrimSpace(anchor.ScopeID) == "" || strings.TrimSpace(anchor.CommitID) == "" {
		return nil, nil
	}
	if l.OverlaidConfig != nil {
		overlaid, err := l.OverlaidConfig(ctx, anchor.ScopeID, anchor.CommitID)
		if err != nil {
			return nil, err
		}
		if overlaid.hasModules {
			return extractExternalModuleCallsForStack(ctx, anchor.RepoID, overlaid.moduleEntries, anchor.BackendRelativePath), nil
		}
	}
	entries, err := l.loadModuleCallEntries(ctx, anchor.ScopeID, anchor.CommitID)
	if err != nil {
		return nil, err
	}
	return extractExternalModuleCallsForStack(ctx, anchor.RepoID, entries, anchor.BackendRelativePath), nil
}

func extractExternalModuleCalls(ctx context.Context, owningRepoID string, entries []moduleCallEntry) []ExternalModuleCall {
	return extractExternalModuleCallsForStack(ctx, owningRepoID, entries, "")
}

// extractExternalModuleCallsScoped is the shared extraction core; restrict limits entries to mapped call-site dirs.
func extractExternalModuleCallsScoped(owningRepoID string, entries []moduleCallEntry, prefixes modulePrefixMap, restrict bool) []ExternalModuleCall {
	if len(entries) == 0 {
		return nil
	}

	type moduleDeclState struct {
		hasLocal    bool
		hasExternal bool
		call        ExternalModuleCall
	}
	byAddr := make(map[string]moduleDeclState)
	repoID := strings.TrimSpace(owningRepoID)
	for _, entry := range entries {
		if strings.TrimSpace(entry.name) == "" {
			continue
		}
		// Classification uses the repo-relative call-site dir so local
		// escapes are judged against the repo root, not an absolute
		// workspace checkout prefix.
		callSiteDir := moduleCallSiteDir(entry)
		source := strings.TrimSpace(entry.source)
		var (
			reason     string
			isExternal bool
		)
		if source != "" {
			_, reason = classifyModuleSource(callSiteDir, source)
			isExternal = isPreservedExternalModuleClassification(reason)
		}

		// restrict prefixes are keyed by repo-relative dirs
		// (stackModulePrefixes); unrestricted prefixes come from
		// buildModulePrefixMapPure and stay keyed by parser `path` dirs.
		lookupDir := callSiteDir
		if !restrict {
			lookupDir = path.Dir(strings.TrimSpace(entry.path))
			if lookupDir == "" {
				lookupDir = "."
			}
		}
		callerPrefixes, reachable := prefixes[lookupDir]
		if restrict && !reachable {
			continue
		}
		if len(callerPrefixes) == 0 {
			callerPrefixes = []string{""}
		}
		moduleUID := ""
		if isExternal {
			moduleUID = resolveExternalModuleUID(repoID, entry)
		}

		for _, prefix := range callerPrefixes {
			moduleAddr := "module." + strings.TrimSpace(entry.name)
			if prefix != "" {
				moduleAddr = prefix + "." + moduleAddr
			}
			prev := byAddr[moduleAddr]
			if !isExternal {
				prev.hasLocal = true
				if prev.hasExternal {
					prev.call = ExternalModuleCall{
						ModuleAddress: moduleAddr,
						OwningRepoID:  repoID,
						Ambiguous:     true,
					}
				}
				byAddr[moduleAddr] = prev
				continue
			}

			next := ExternalModuleCall{
				ModuleAddress:  moduleAddr,
				ModuleSource:   source,
				Classification: reason,
				OwningRepoID:   repoID,
				ModuleUID:      moduleUID,
				SourceFilePath: strings.TrimSpace(entry.path),
			}
			if prev.hasLocal {
				prev.hasExternal = true
				prev.call = ExternalModuleCall{
					ModuleAddress: moduleAddr,
					OwningRepoID:  repoID,
					Ambiguous:     true,
				}
				byAddr[moduleAddr] = prev
				continue
			}
			if !prev.hasExternal {
				prev.hasExternal = true
				prev.call = next
				byAddr[moduleAddr] = prev
				continue
			}
			if prev.call.Ambiguous || prev.call.ModuleUID != next.ModuleUID || prev.call.ModuleSource != next.ModuleSource {
				prev.call = ExternalModuleCall{
					ModuleAddress: moduleAddr,
					OwningRepoID:  repoID,
					Ambiguous:     true,
				}
			}
			byAddr[moduleAddr] = prev
		}
	}

	out := make([]ExternalModuleCall, 0, len(byAddr))
	for _, state := range byAddr {
		if !state.hasExternal {
			continue
		}
		out = append(out, state.call)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ModuleAddress < out[j].ModuleAddress
	})
	return out
}

func isPreservedExternalModuleClassification(reason string) bool {
	switch reason {
	case unresolvedReasonExternalRegistry,
		unresolvedReasonExternalGit,
		unresolvedReasonExternalArchive,
		unresolvedReasonCrossRepoLocal:
		return true
	default:
		return false
	}
}

func resolveExternalModuleUID(repoID string, entry moduleCallEntry) string {
	if uid := strings.TrimSpace(entry.uid); uid != "" {
		return uid
	}
	cleanPath := entry.effectiveRelativePath()
	cleanName := strings.TrimSpace(entry.name)
	if repoID == "" || cleanPath == "" || cleanName == "" || entry.lineNumber <= 0 {
		return ""
	}
	return content.CanonicalEntityID(repoID, cleanPath, "TerraformModule", cleanName, entry.lineNumber)
}

func coerceJSONInt(raw any) int {
	switch typed := raw.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}

// IsExternalModuleSource reports whether a Terraform module `source` attribute
// declared in filePath resolves outside the declaring repository (registry,
// git, archive, or cross-repo local escape).
func IsExternalModuleSource(filePath, source string) bool {
	if strings.TrimSpace(source) == "" {
		return false
	}
	callSiteDir := path.Dir(strings.TrimSpace(filePath))
	if callSiteDir == "" {
		callSiteDir = "."
	}
	_, reason := classifyModuleSource(callSiteDir, source)
	return isPreservedExternalModuleClassification(reason)
}

func isExternalGitModuleSource(trimmed, lower string) bool {
	if strings.HasPrefix(lower, "git::") ||
		strings.HasPrefix(lower, "git@") ||
		strings.HasPrefix(lower, "ssh://") ||
		strings.HasPrefix(lower, "https://github.com/") ||
		strings.HasPrefix(lower, "https://gitlab.com/") ||
		strings.HasPrefix(lower, "https://bitbucket.org/") ||
		strings.HasPrefix(lower, "github.com/") ||
		strings.HasPrefix(lower, "gitlab.com/") ||
		strings.HasPrefix(lower, "bitbucket.org/") {
		return true
	}
	base, _, _ := strings.Cut(lower, "?")
	start := 0
	if idx := strings.Index(base, "://"); idx >= 0 {
		start = idx + 3
	}
	if subIdx := strings.Index(base[start:], "//"); subIdx >= 0 {
		base = base[:start+subIdx]
	}
	return strings.HasSuffix(base, ".git")
}

func isExternalRegistryModuleSource(trimmed, lower string) bool {
	if rest, hasTFR := strings.CutPrefix(lower, "tfr://"); hasTFR {
		if strings.HasPrefix(rest, "/") {
			return strings.TrimLeft(rest, "/") != ""
		}
		host, pathRest, hasSlash := strings.Cut(rest, "/")
		return hasSlash && isRegistryHostname(host, false) && strings.TrimSpace(pathRest) != ""
	}
	base, _, _ := strings.Cut(trimmed, "?")
	base, _, _ = strings.Cut(base, "//")
	segments := strings.Split(base, "/")
	switch len(segments) {
	case 3:
		return segments[0] != "" && segments[1] != "" && segments[2] != "" &&
			!strings.HasPrefix(segments[0], ".") &&
			!strings.ContainsAny(base, "\\:")
	case 4:
		if !isRegistryHostname(segments[0], true) {
			return false
		}
		for _, seg := range segments[1:] {
			if seg == "" || strings.HasPrefix(seg, ".") || strings.ContainsAny(seg, "\\:") {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func isRegistryHostname(segment string, requireDot bool) bool {
	if strings.ContainsAny(segment, "\\ \t") {
		return false
	}
	host := segment
	if idx := strings.LastIndex(segment, ":"); idx >= 0 {
		host = segment[:idx]
		if !isAllDigits(segment[idx+1:]) {
			return false
		}
	}
	if host == "" || strings.Contains(host, ":") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.HasPrefix(host, "-") {
		return false
	}
	if requireDot {
		return strings.Contains(host, ".")
	}
	return true
}

// ParseGitModuleSource extracts the normalized repository key (e.g.
// "github.com/org/tf-rds") and optional cleaned subdirectory (e.g.
// "modules/cluster") from an external_git Terraform module source string.
func ParseGitModuleSource(source string) (repoKey string, subdir string, ok bool) {
	trimmed := strings.TrimSpace(source)
	lower := strings.ToLower(trimmed)
	if !isExternalGitModuleSource(trimmed, lower) {
		return "", "", false
	}
	s := trimmed
	if strings.HasPrefix(lower, "git::") {
		s = s[len("git::"):]
	}
	s, _, _ = strings.Cut(s, "?")
	start := 0
	if idx := strings.Index(s, "://"); idx >= 0 {
		start = idx + 3
	}
	if subIdx := strings.Index(s[start:], "//"); subIdx >= 0 {
		rawSub := strings.Trim(s[start+subIdx+2:], "/")
		if rawSub != "" {
			cleaned := path.Clean(rawSub)
			if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
				return "", "", false
			}
			if cleaned != "." {
				subdir = cleaned
			}
		}
		s = s[:start+subIdx]
	}
	repoKey = NormalizeGitRepoURL(s)
	if repoKey == "" {
		return "", "", false
	}
	return repoKey, subdir, true
}

// NormalizeGitRepoURL normalizes a git remote URL into lowercase
// "host/org/repo" form (stripping scheme, userinfo, explicit numeric port on
// scheme URLs, trailing slashes, and ".git").
func NormalizeGitRepoURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s, _, _ = strings.Cut(s, "?")
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "git::") {
		s = s[len("git::"):]
		lower = strings.ToLower(s)
	}
	hadScheme := false
	for _, prefix := range []string{"https://", "http://", "ssh://"} {
		if strings.HasPrefix(lower, prefix) {
			s = s[len(prefix):]
			hadScheme = true
			break
		}
	}
	if hadScheme {
		if atIdx := strings.Index(s, "@"); atIdx >= 0 {
			if slashIdx := strings.Index(s, "/"); slashIdx < 0 || atIdx < slashIdx {
				s = s[atIdx+1:]
			}
		}
		host, repoPath, hasSlash := strings.Cut(s, "/")
		if !hasSlash || host == "" {
			return ""
		}
		if h, port, hasColon := strings.Cut(host, ":"); hasColon && h != "" && isAllDigits(port) {
			host = h
		}
		s = host + "/" + strings.TrimLeft(repoPath, "/")
	} else {
		if atIdx := strings.Index(s, "@"); atIdx >= 0 {
			slashIdx := strings.Index(s, "/")
			colonIdx := strings.Index(s, ":")
			if (slashIdx < 0 || atIdx < slashIdx) && (colonIdx < 0 || atIdx < colonIdx) {
				s = s[atIdx+1:]
			}
		}
		if host, repoPath, hasColon := strings.Cut(s, ":"); hasColon && !strings.Contains(host, "/") {
			s = host + "/" + strings.TrimLeft(repoPath, "/")
		}
	}
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	if strings.HasSuffix(strings.ToLower(s), ".git") {
		s = s[:len(s)-4]
	}
	s = strings.ToLower(strings.TrimRight(s, "/"))
	if !strings.Contains(s, "/") {
		return ""
	}
	return s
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

// MatchIndexedGitModuleRepo finds the unique active git repository scope
// matching repoKey (normalized "host/org/repo"). Returns ambiguous=true when
// more than one distinct repo matches.
func MatchIndexedGitModuleRepo(repoKey string, repos []IndexedGitModuleRepo) (matched IndexedGitModuleRepo, found bool, ambiguous bool) {
	repoKey = strings.ToLower(strings.TrimSpace(repoKey))
	if repoKey == "" || len(repos) == 0 {
		return IndexedGitModuleRepo{}, false, false
	}
	var slug string
	if _, rest, hasSlash := strings.Cut(repoKey, "/"); hasSlash && rest != "" {
		slug = rest
	}
	var matches []IndexedGitModuleRepo
	seenRepo := map[string]struct{}{}
	for _, repo := range repos {
		normRemote := NormalizeGitRepoURL(repo.RemoteURL)
		isMatch := false
		if normRemote != "" {
			isMatch = normRemote == repoKey
		} else if slug != "" && strings.EqualFold(strings.Trim(strings.TrimSpace(repo.RepoSlug), "/"), slug) {
			isMatch = true
		}
		if !isMatch {
			continue
		}
		key := strings.TrimSpace(repo.RepoID)
		if key == "" {
			key = strings.TrimSpace(repo.ScopeID)
		}
		if _, dup := seenRepo[key]; dup {
			continue
		}
		seenRepo[key] = struct{}{}
		matches = append(matches, repo)
	}
	if len(matches) == 0 {
		return IndexedGitModuleRepo{}, false, false
	}
	if len(matches) > 1 {
		return IndexedGitModuleRepo{}, false, true
	}
	return matches[0], true, false
}
