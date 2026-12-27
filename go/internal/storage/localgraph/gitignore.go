// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"bufio"
	"os"
	"path"
	"path/filepath"
	"strings"
)

var defaultPrunedDirs = map[string]struct{}{
	".git":         {},
	".hg":          {},
	".svn":         {},
	"node_modules": {},
	"vendor":       {},
	"dist":         {},
	"build":        {},
	"target":       {},
	".next":        {},
	".venv":        {},
	"__pycache__":  {},
}

var extLanguageMap = map[string]string{
	".go":    "go",
	".ts":    "typescript",
	".tsx":   "typescript",
	".js":    "javascript",
	".jsx":   "javascript",
	".mjs":   "javascript",
	".cjs":   "javascript",
	".py":    "python",
	".rs":    "rust",
	".java":  "java",
	".rb":    "ruby",
	".php":   "php",
	".c":     "c",
	".h":     "c",
	".cc":    "cpp",
	".cpp":   "cpp",
	".cxx":   "cpp",
	".hpp":   "cpp",
	".hh":    "cpp",
	".cs":    "csharp",
	".kt":    "kotlin",
	".kts":   "kotlin",
	".swift": "swift",
}

func isPrunedDirName(name string) bool {
	_, ok := defaultPrunedDirs[name]
	return ok
}

func classifySourceFile(relPath string) (language string, extractor string, supported bool) {
	ext := strings.ToLower(path.Ext(relPath))
	lang, ok := extLanguageMap[ext]
	if !ok {
		return "", "", false
	}
	if lang == "go" {
		return lang, ExtractorGoAST, true
	}
	return lang, nonGoExtractorForLanguage(lang), true
}

type gitignoreRule struct {
	baseDir  string // slash-normalized relative dir ("" for root)
	pattern  string
	negated  bool
	dirOnly  bool
	anchored bool
}

type gitignoreMatcher struct {
	rules []gitignoreRule
}

func loadGitignoreFile(rootDir, relDir string) []gitignoreRule {
	var filePath string
	if relDir == "" || relDir == "." {
		filePath = filepath.Join(rootDir, ".gitignore")
		relDir = ""
	} else {
		filePath = filepath.Join(rootDir, filepath.FromSlash(relDir), ".gitignore")
	}

	// #nosec G304 -- filePath joins rootDir and walked relDir with literal .gitignore filename.
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer func() {
		_ = f.Close()
	}()

	var rules []gitignoreRule
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rule := parseGitignoreLine(relDir, line)
		if rule.pattern != "" {
			rules = append(rules, rule)
		}
	}
	return rules
}

func parseGitignoreLine(baseDir, line string) gitignoreRule {
	rule := gitignoreRule{baseDir: baseDir}
	if strings.HasPrefix(line, "!") {
		rule.negated = true
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		rule.dirOnly = true
		line = strings.TrimRight(line, "/")
	}
	if strings.HasPrefix(line, "/") {
		rule.anchored = true
		line = strings.TrimLeft(line, "/")
	} else if strings.Contains(line, "/") {
		rule.anchored = true
	}
	rule.pattern = line
	return rule
}

func (m *gitignoreMatcher) addRules(rules []gitignoreRule) {
	if len(rules) == 0 {
		return
	}
	m.rules = append(m.rules, rules...)
}

func (m *gitignoreMatcher) isIgnored(relPath string, isDir bool) bool {
	if len(m.rules) == 0 {
		return false
	}
	relPath = strings.TrimPrefix(path.Clean(filepath.ToSlash(relPath)), "./")
	ignored := false
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		if ruleMatches(r, relPath) {
			ignored = !r.negated
		}
	}
	return ignored
}

func ruleMatches(r gitignoreRule, relPath string) bool {
	sub := relPath
	if r.baseDir != "" {
		prefix := r.baseDir + "/"
		if !strings.HasPrefix(relPath, prefix) {
			return false
		}
		sub = strings.TrimPrefix(relPath, prefix)
	}

	if r.anchored {
		return matchGlob(r.pattern, sub)
	}

	// Unanchored pattern matches basename or any suffix segment.
	if matchGlob(r.pattern, path.Base(sub)) {
		return true
	}
	return matchGlob(r.pattern, sub)
}

func matchGlob(pattern, target string) bool {
	if !strings.Contains(pattern, "**") {
		matched, err := path.Match(pattern, target)
		return err == nil && matched
	}

	// Support basic ** patterns (prefix/**, **/suffix, a/**/b).
	if strings.HasPrefix(pattern, "**/") {
		suffix := strings.TrimPrefix(pattern, "**/")
		if matchGlob(suffix, target) {
			return true
		}
		parts := strings.Split(target, "/")
		for i := 1; i < len(parts); i++ {
			if matchGlob(suffix, strings.Join(parts[i:], "/")) {
				return true
			}
		}
		return false
	}
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "/**")
		return target == prefix || strings.HasPrefix(target, prefix+"/")
	}
	parts := strings.SplitN(pattern, "/**/", 2)
	if len(parts) == 2 {
		if !strings.HasPrefix(target, parts[0]+"/") {
			return false
		}
		rest := strings.TrimPrefix(target, parts[0]+"/")
		return matchGlob("**/"+parts[1], rest)
	}
	return false
}
