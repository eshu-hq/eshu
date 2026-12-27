// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func discoverWorktreeGoLayout(absRoot string) (modDirs, goFiles []string, err error) {
	err = filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != absRoot {
				if _, skip := skippedWalkDirs[name]; skip || strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if name == "go.mod" {
			modDirs = append(modDirs, filepath.Dir(p))
			return nil
		}
		if strings.HasSuffix(name, ".go") {
			if rel, ok := relWithinRoot(absRoot, p); ok {
				goFiles = append(goFiles, rel)
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("walk %s: %w", absRoot, err)
	}
	sort.Strings(modDirs)
	sort.Strings(goFiles)
	return modDirs, goFiles, nil
}

func normalizeIndexedGoFiles(provided, discovered []string) []string {
	src := provided
	if len(src) == 0 {
		src = discovered
	}
	seen := make(map[string]struct{}, len(src))
	for _, p := range src {
		norm := filepath.ToSlash(filepath.Clean(p))
		if strings.HasSuffix(norm, ".go") {
			seen[norm] = struct{}{}
		}
	}
	return sortedKeys(seen)
}

func scanIndexedFiles(absRoot string, goFiles []string) (map[string]FileASTScan, map[string]struct{}, []Blocker) {
	scans := make(map[string]FileASTScan, len(goFiles))
	generated := make(map[string]struct{})
	var blockers []Blocker

	for _, relPath := range goFiles {
		fullPath := filepath.Join(absRoot, filepath.FromSlash(relPath))
		// #nosec G304 -- reads indexed Go source file under the resolved local worktree root.
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		scan := ScanFileAST(relPath, data)
		scans[relPath] = scan
		if scan.Generated {
			generated[relPath] = struct{}{}
		}
		blockers = append(blockers, scan.Blockers...)
	}
	return scans, generated, blockers
}

func classifyUncoveredFiles(
	absRoot string,
	modDirs, indexedGoFiles []string,
	includeTests bool,
	scans map[string]FileASTScan,
	covered, failed map[string]struct{},
	blockers *[]Blocker,
) {
	for _, relPath := range indexedGoFiles {
		if !includeTests && strings.HasSuffix(relPath, "_test.go") {
			continue
		}
		if _, ok := covered[relPath]; ok {
			continue
		}
		if _, ok := failed[relPath]; ok {
			continue
		}
		scan := scans[relPath]
		inMod := fileBelongsToAnyModule(absRoot, modDirs, relPath)
		if inMod && scan.HasBuildTags {
			*blockers = append(*blockers, Blocker{
				Path:   relPath,
				Kind:   BlockerUncompiledBuildTag,
				Line:   1,
				Detail: "excluded from packages.Load by build constraint",
			})
			continue
		}
		*blockers = append(*blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerMissingCompilerCoverage,
			Line:   0,
			Detail: missingCoverageDetail(inMod),
		})
	}
}

func missingCoverageDetail(inMod bool) string {
	if !inMod {
		return "no enclosing go.mod found"
	}
	return "not included in compiled Go packages"
}

func fileBelongsToAnyModule(absRoot string, modDirs []string, relPath string) bool {
	absFile := filepath.Join(absRoot, filepath.FromSlash(relPath))
	for _, modDir := range modDirs {
		if _, ok := relWithinRoot(modDir, absFile); ok {
			return true
		}
	}
	return false
}

func markModuleFilesErrored(
	absRoot, modDir string,
	indexedGoFiles []string,
	msg string,
	failed map[string]struct{},
	blockers *[]Blocker,
) {
	for _, relPath := range indexedGoFiles {
		absFile := filepath.Join(absRoot, filepath.FromSlash(relPath))
		if _, ok := relWithinRoot(modDir, absFile); !ok {
			continue
		}
		failed[relPath] = struct{}{}
		*blockers = append(*blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerTypecheckError,
			Line:   0,
			Detail: msg,
		})
	}
}

func relModPath(absRoot, modDir string) string {
	if modDir == absRoot {
		return "."
	}
	if rel, ok := relWithinRoot(absRoot, modDir); ok {
		return rel
	}
	return modDir
}

func pureGoEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "CGO_ENABLED=") {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "CGO_ENABLED=0")
	return out
}
