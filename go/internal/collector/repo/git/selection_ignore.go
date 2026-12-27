// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

type collectorGitignoreSpec struct {
	patterns []collectorGitignorePattern
}

type collectorGitignorePattern struct {
	raw      string
	negated  bool
	dirOnly  bool
	anchored bool
	hasGlob  bool
}

func isCollectorGitignoredInRepo(
	repoRoot string,
	filePath string,
	cache map[string]*collectorGitignoreSpec,
) bool {
	return isCollectorIgnoredInRepo(repoRoot, filePath, ".gitignore", cache)
}

func isCollectorEshuignoredInRepo(
	repoRoot string,
	filePath string,
	cache map[string]*collectorGitignoreSpec,
) bool {
	return isCollectorIgnoredInRepo(repoRoot, filePath, ".eshuignore", cache)
}

func isCollectorIgnoredInRepo(
	repoRoot string,
	filePath string,
	ignoreFileName string,
	cache map[string]*collectorGitignoreSpec,
) bool {
	if !collectorPathWithinRoot(repoRoot, filePath) {
		return false
	}
	ignored := false
	for _, dir := range collectorAncestorDirs(repoRoot, filePath) {
		spec := loadCollectorGitignoreSpec(filepath.Join(dir, ignoreFileName), cache)
		if spec == nil {
			continue
		}
		rel, err := filepath.Rel(dir, filePath)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		for _, pattern := range spec.patterns {
			if pattern.matches(rel) {
				ignored = !pattern.negated
			}
		}
	}
	return ignored
}

func collectorPathWithinRoot(root string, target string) bool {
	root = filepath.Clean(root)
	target = filepath.Clean(target)
	if root == target {
		return true
	}
	return strings.HasPrefix(target, root+string(os.PathSeparator))
}

func collectorAncestorDirs(repoRoot string, filePath string) []string {
	current := filepath.Clean(filepath.Dir(filePath))
	root := filepath.Clean(repoRoot)
	dirs := make([]string, 0, 8)
	for {
		dirs = append(dirs, current)
		if current == root {
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	for i, j := 0, len(dirs)-1; i < j; i, j = i+1, j-1 {
		dirs[i], dirs[j] = dirs[j], dirs[i]
	}
	return dirs
}

func loadCollectorGitignoreSpec(path string, cache map[string]*collectorGitignoreSpec) *collectorGitignoreSpec {
	normalized := filepath.Clean(path)
	if spec, ok := cache[normalized]; ok {
		return spec
	}
	contents, err := os.ReadFile(normalized)
	if err != nil {
		cache[normalized] = nil
		return nil
	}
	spec := parseCollectorGitignoreSpec(strings.Split(string(contents), "\n"))
	cache[normalized] = spec
	return spec
}

func parseCollectorGitignoreSpec(lines []string) *collectorGitignoreSpec {
	patterns := make([]collectorGitignorePattern, 0, len(lines))
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pattern := collectorGitignorePattern{}
		if strings.HasPrefix(line, "!") {
			pattern.negated = true
			line = strings.TrimPrefix(line, "!")
		}
		if strings.HasPrefix(line, "/") {
			pattern.anchored = true
			line = strings.TrimPrefix(line, "/")
		}
		if strings.HasSuffix(line, "/") {
			pattern.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pattern.raw = filepath.ToSlash(line)
		pattern.hasGlob = strings.ContainsAny(pattern.raw, "*?[")
		patterns = append(patterns, pattern)
	}
	if len(patterns) == 0 {
		return nil
	}
	return &collectorGitignoreSpec{patterns: patterns}
}

func (p collectorGitignorePattern) matches(rel string) bool {
	rel = filepath.ToSlash(filepath.Clean(rel))
	if rel == "." {
		return false
	}
	if !p.hasGlob {
		return p.matchesLiteral(rel)
	}
	return p.matchesGlob(rel)
}

func (p collectorGitignorePattern) matchesLiteral(rel string) bool {
	if p.dirOnly {
		return rel == p.raw || strings.HasPrefix(rel, p.raw+"/")
	}
	if strings.Contains(p.raw, "/") {
		if rel == p.raw {
			return true
		}
		return !p.anchored && strings.HasSuffix(rel, "/"+p.raw)
	}
	return path.Base(rel) == p.raw || collectorPathHasSegment(rel, p.raw)
}

func (p collectorGitignorePattern) matchesGlob(rel string) bool {
	if p.dirOnly {
		return rel == p.raw || strings.HasPrefix(rel, p.raw+"/")
	}
	if strings.Contains(p.raw, "/") {
		if matched, _ := path.Match(p.raw, rel); matched {
			return true
		}
		if p.anchored {
			return false
		}
		for _, candidate := range collectorSuffixCandidates(rel) {
			if matched, _ := path.Match(p.raw, candidate); matched {
				return true
			}
		}
		return false
	}
	base := path.Base(rel)
	if matched, _ := path.Match(p.raw, base); matched {
		return true
	}
	for _, segment := range strings.Split(rel, "/") {
		if matched, _ := path.Match(p.raw, segment); matched {
			return true
		}
	}
	return false
}

// isCollectorTrackedFile reports whether rel — a path already relative to
// the repo root the tracked set was resolved against — is a member of
// tracked (issue #5591). A nil/empty tracked set (no resolver, or the
// resolver reported ok=false) always reports false, matching the pre-#5591
// behavior of not knowing which files git tracks.
func isCollectorTrackedFile(rel string, tracked map[string]struct{}) bool {
	if len(tracked) == 0 {
		return false
	}
	rel = filepath.ToSlash(filepath.Clean(rel))
	_, ok := tracked[rel]
	return ok
}

// collectorTrackedPathsUnderDir reports whether any path in tracked is
// dirRel itself or lives beneath it (issue #5591). shouldSkipFilesystemEntry
// uses this before pruning a whole directory on a gitignore match: a
// directory-level prune (filepath.SkipDir) would hide every file beneath it,
// including a tracked file that a per-file gitignore check would otherwise
// have kept, so the directory must not be pruned via gitignore when it
// contains at least one tracked path. This does not affect .eshuignore,
// which still prunes the directory unconditionally.
func collectorTrackedPathsUnderDir(dirRel string, tracked map[string]struct{}) bool {
	if len(tracked) == 0 {
		return false
	}
	dirRel = filepath.ToSlash(filepath.Clean(dirRel))
	if dirRel == "." {
		return true
	}
	prefix := dirRel + "/"
	for trackedPath := range tracked {
		if trackedPath == dirRel || strings.HasPrefix(trackedPath, prefix) {
			return true
		}
	}
	return false
}

func collectorPathHasSegment(rel string, segment string) bool {
	for {
		before, after, ok := strings.Cut(rel, "/")
		if !ok {
			return rel == segment
		}
		if before == segment {
			return true
		}
		rel = after
	}
}

func collectorSuffixCandidates(rel string) []string {
	parts := strings.Split(rel, "/")
	candidates := make([]string, 0, len(parts))
	for i := range parts {
		candidates = append(candidates, strings.Join(parts[i:], "/"))
	}
	return candidates
}

func shouldSkipFilesystemEntry(
	repoRoot string,
	fullPath string,
	rel string,
	name string,
	isDir bool,
	caches collectorIgnoreCaches,
) bool {
	if name == ".DS_Store" {
		return true
	}
	if strings.HasPrefix(name, ".") && !preserveFilesystemHiddenPath(rel) {
		return true
	}
	if isCollectorEshuignoredInRepo(repoRoot, fullPath, caches.eshuignore) {
		return true
	}
	ignoreRoot := caches.tracked.ignoreRootFor(fullPath, repoRoot)
	if isCollectorGitignoredInRepo(ignoreRoot, fullPath, caches.gitignore) &&
		!caches.tracked.trackedFile(fullPath) {
		return true
	}
	if isDir {
		probePath := filepath.Join(fullPath, "__eshu_dir_probe__")
		if isCollectorEshuignoredInRepo(repoRoot, probePath, caches.eshuignore) {
			return true
		}
		if isCollectorGitignoredInRepo(caches.tracked.ignoreRootFor(probePath, repoRoot), probePath, caches.gitignore) &&
			!caches.tracked.trackedUnderDir(fullPath) {
			return true
		}
	}
	return rel == "."
}

func isCollectorIgnoreControlFile(name string) bool {
	return name == ".gitignore" || name == ".eshuignore"
}

type collectorIgnoreCaches struct {
	gitignore  map[string]*collectorGitignoreSpec
	eshuignore map[string]*collectorGitignoreSpec
	tracked    *collectorTrackedResolver
}

func newCollectorIgnoreCaches() collectorIgnoreCaches {
	return collectorIgnoreCaches{
		gitignore:  make(map[string]*collectorGitignoreSpec),
		eshuignore: make(map[string]*collectorGitignoreSpec),
	}
}

func fingerprintTree(root string) (string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve fingerprint root %q: %w", root, err)
	}
	files := make([]string, 0)
	ignoreCaches := newCollectorIgnoreCaches()
	ignoreCaches.tracked = &collectorTrackedResolver{
		resolve:   func(string) (map[string]struct{}, bool) { return nil, true },
		walkRoot:  root,
		rootByDir: make(map[string]string),
		setByRoot: make(map[string]map[string]struct{}),
	}
	if err := filepath.WalkDir(root, func(p string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		name := entry.Name()
		if isCollectorIgnoreControlFile(name) {
			if !entry.IsDir() {
				files = append(files, p)
			}
			return nil
		}
		if shouldSkipFilesystemEntry(root, p, rel, name, entry.IsDir(), ignoreCaches) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 || entry.IsDir() {
			return nil
		}
		files = append(files, p)
		return nil
	}); err != nil {
		return "", fmt.Errorf("walk fingerprint root %q: %w", root, err)
	}
	sort.Strings(files)
	digest := sha256.New()
	for _, filePath := range files {
		rel, err := filepath.Rel(root, filePath)
		if err != nil {
			continue
		}
		info, err := os.Stat(filePath)
		if err != nil {
			continue
		}
		_, _ = digest.Write([]byte(filepath.ToSlash(rel)))
		_, _ = fmt.Fprintf(digest, "%d:%d", info.ModTime().UnixNano(), info.Size())
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
