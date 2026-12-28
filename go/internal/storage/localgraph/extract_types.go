// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
	"strings"
)

type extractedNode struct {
	UID        string
	Path       string
	Name       string
	Qualified  string
	Kind       string
	Language   string
	Extractor  string
	Exported   bool
	IsTest     bool
	StartLine  int
	EndLine    int
	Signature  string
	Receiver   string
	ModulePath string
}

type extractedRawRef struct {
	SourceUID  string
	SourcePath string
	EdgeKind   string
	TargetName string
	Qualifier  string
	Line       int
}

type extractedFile struct {
	Path        string
	ContentHash string
	Language    string
	Extractor   string
	LineCount   int
	SizeBytes   int64
	MtimeNS     int64
	ModulePath  string
	Nodes       []extractedNode
	RawRefs     []extractedRawRef
}

func fileModuleUID(relPath string) string {
	return "file:" + relPath
}

func moduleNodeUID(modulePath string) string {
	return "module:" + modulePath
}

func relativeModulePath(relPath string) string {
	dir := path.Dir(relPath)
	if dir == "" {
		return "."
	}
	return dir
}

func countLines(src []byte) int {
	if len(src) == 0 {
		return 0
	}
	n := bytes.Count(src, []byte{'\n'})
	if src[len(src)-1] != '\n' {
		n++
	}
	return n
}

type uidAllocator struct {
	seen map[string]int
}

func newUIDAllocator() *uidAllocator {
	return &uidAllocator{seen: make(map[string]int)}
}

func (a *uidAllocator) next(relPath, kind, receiver, name string) string {
	var base string
	if receiver != "" {
		base = fmt.Sprintf("%s:%s:%s.%s", relPath, kind, receiver, name)
	} else {
		base = fmt.Sprintf("%s:%s:%s", relPath, kind, name)
	}
	a.seen[base]++
	if a.seen[base] == 1 {
		return base
	}
	return fmt.Sprintf("%s#%d", base, a.seen[base])
}

func qualifiedSymbolName(modulePath, receiver, name string) string {
	var parts []string
	if modulePath != "" && modulePath != "." {
		parts = append(parts, modulePath)
	}
	if receiver != "" {
		parts = append(parts, receiver)
	}
	parts = append(parts, name)
	return strings.Join(parts, ".")
}

func extractFileContent(relPath, contentHash, language, extractor string, src []byte) extractedFile {
	language = detectHeaderLanguage(relPath, language, src)
	modulePath := relativeModulePath(relPath)
	base := extractedFile{
		Path:        relPath,
		ContentHash: contentHash,
		Language:    language,
		Extractor:   extractor,
		LineCount:   countLines(src),
		SizeBytes:   int64(len(src)),
		ModulePath:  modulePath,
	}

	switch extractor {
	case ExtractorGoAST:
		return extractGoFile(base, src)
	case ExtractorTreeSitter:
		return extractTreeSitterFile(base, src)
	default:
		return extractLexicalFile(base, src)
	}
}

func dedupRawRefs(refs []extractedRawRef) []extractedRawRef {
	if len(refs) <= 1 {
		return refs
	}
	type key struct {
		sourceUID  string
		edgeKind   string
		targetName string
		qualifier  string
		line       int
	}
	seen := make(map[key]struct{}, len(refs))
	out := make([]extractedRawRef, 0, len(refs))
	for _, r := range refs {
		if r.TargetName == "" || r.SourceUID == "" {
			continue
		}
		k := key{
			sourceUID:  r.SourceUID,
			edgeKind:   r.EdgeKind,
			targetName: r.TargetName,
			qualifier:  r.Qualifier,
			line:       r.Line,
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, r)
	}
	return out
}

var (
	reCppStdInclude = regexp.MustCompile(`^\s*#\s*include\s*<([a-z_]+)>`)
	reCppNamespace  = regexp.MustCompile(`\b(?:using\s+namespace\b|namespace\s+(?:[A-Za-z_][A-Za-z0-9_]*|\{|::))`)
	reCppTemplate   = regexp.MustCompile(`\btemplate\s*<`)
	reCppClassDecl  = regexp.MustCompile(`(?:^|[;{}:])\s*(?:friend\s+)?class\s+(?:[A-Za-z_][A-Za-z0-9_]*|\[\[)|\benum\s+(?:class|struct)\b`)
	reCppScopeRes   = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*\s*::\s*~?[A-Za-z_][A-Za-z0-9_]*`)
	reCppAccessSpec = regexp.MustCompile(`(?:^|[;{}])\s*(?:public|private|protected)\s*:`)
	reCppKeyword    = regexp.MustCompile(`\b(?:constexpr|nullptr|noexcept|typename|virtual|explicit|mutable|decltype|static_cast|dynamic_cast|reinterpret_cast|const_cast)\b`)
	// Only match C++ operator overload syntax that is grammatically impossible
	// in C so pure-C headers using `operator` as an identifier never false-positive.
	reCppOperator = regexp.MustCompile(`\boperator\s*(?:\[\s*\]\s*\(|<=>|->\*|(?:new|delete)\s*\[\s*\]\s*\()`)
)

var cppStdHeaders = map[string]struct{}{
	"algorithm":     {},
	"array":         {},
	"atomic":        {},
	"chrono":        {},
	"cstdint":       {},
	"cstdio":        {},
	"cstdlib":       {},
	"cstring":       {},
	"deque":         {},
	"filesystem":    {},
	"fstream":       {},
	"functional":    {},
	"iostream":      {},
	"list":          {},
	"map":           {},
	"memory":        {},
	"mutex":         {},
	"optional":      {},
	"queue":         {},
	"set":           {},
	"span":          {},
	"sstream":       {},
	"stack":         {},
	"stdexcept":     {},
	"string":        {},
	"string_view":   {},
	"thread":        {},
	"tuple":         {},
	"type_traits":   {},
	"unordered_map": {},
	"unordered_set": {},
	"utility":       {},
	"variant":       {},
	"vector":        {},
}

// detectHeaderLanguage upgrades C-classified `.h` headers to `"cpp"` when their
// non-comment, non-string contents contain genuine C++ syntax or standard C++
// library includes. Pure C headers with `#ifdef __cplusplus` / `extern "C"`
// compatibility guards remain `"c"`.
func detectHeaderLanguage(relPath, language string, src []byte) string {
	if language != "c" || !strings.EqualFold(path.Ext(relPath), ".h") {
		return language
	}
	cleanLines := stripCommentsAndStrings(src, "cpp")
	for _, line := range cleanLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if m := reCppStdInclude.FindStringSubmatch(trimmed); len(m) == 2 {
				if _, ok := cppStdHeaders[m[1]]; ok {
					return "cpp"
				}
			}
			continue
		}
		if reCppNamespace.MatchString(line) ||
			reCppTemplate.MatchString(line) ||
			reCppClassDecl.MatchString(line) ||
			reCppScopeRes.MatchString(line) ||
			reCppAccessSpec.MatchString(line) ||
			reCppKeyword.MatchString(line) ||
			reCppOperator.MatchString(line) {
			return "cpp"
		}
	}
	return "c"
}
