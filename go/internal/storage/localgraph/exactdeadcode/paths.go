// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package exactdeadcode

import (
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

func normalizeRelPath(p string) string {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if p == "" {
		return ""
	}
	cleaned := path.Clean(p)
	cleaned = strings.TrimPrefix(cleaned, "/")
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "." {
		return ""
	}
	return cleaned
}

func pathInScope(relPath, scopePrefix string) bool {
	p := normalizeRelPath(relPath)
	s := normalizeRelPath(scopePrefix)
	if s == "" {
		return true
	}
	return p == s || strings.HasPrefix(p, s+"/")
}

func pathDir(relPath string) string {
	p := normalizeRelPath(relPath)
	if p == "" {
		return ""
	}
	dir := path.Dir(p)
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

func hasPathSegment(relPath, seg string) bool {
	p := normalizeRelPath(relPath)
	if p == "" {
		return false
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == seg {
			return true
		}
	}
	return false
}

// moduleRootPrefixForPath returns the inferred Go module visibility root prefix
// for an internal/ or cmd/ path (for example "go" for "go/internal/foo/bar.go",
// or "" for "internal/foo/bar.go"). For other paths it returns "".
func moduleRootPrefixForPath(relPath string) string {
	p := normalizeRelPath(relPath)
	if p == "" {
		return ""
	}
	parts := strings.Split(p, "/")
	for i, part := range parts {
		if part == "internal" || part == "cmd" {
			return strings.Join(parts[:i], "/")
		}
	}
	return ""
}

func isGoLanguage(lang string) bool {
	return strings.EqualFold(strings.TrimSpace(lang), "go")
}

func isGoNode(n NodeRecord, fileByPath map[string]FileRecord) bool {
	if isGoLanguage(n.Language) {
		return true
	}
	p := normalizeRelPath(n.Path)
	if f, ok := fileByPath[p]; ok && isGoLanguage(f.Language) {
		return true
	}
	return strings.HasSuffix(p, ".go")
}

func isGoExported(name string) bool {
	if name == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(name)
	return unicode.IsUpper(r)
}

func isCallableKind(kind string) bool {
	return kind == "function" || kind == "method"
}

func isTestFileRecord(f FileRecord) bool {
	return f.IsTest || IsGoTestFile(f.Path)
}

func isTestPath(relPath string, fileByPath map[string]FileRecord) bool {
	p := normalizeRelPath(relPath)
	if f, ok := fileByPath[p]; ok && f.IsTest {
		return true
	}
	return IsGoTestFile(p)
}

func dedupAndSortBlockers(in []BlockerRecord) []BlockerRecord {
	if len(in) == 0 {
		return []BlockerRecord{}
	}
	type key struct {
		path   string
		kind   string
		line   int
		detail string
	}
	seen := make(map[key]struct{}, len(in))
	out := make([]BlockerRecord, 0, len(in))
	for _, b := range in {
		b.Path = normalizeRelPath(b.Path)
		k := key{path: b.Path, kind: b.Kind, line: b.Line, detail: b.Detail}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Detail < out[j].Detail
	})
	return out
}

func dedupAndSortRoots(in []SymbolRootRecord) []SymbolRootRecord {
	if len(in) == 0 {
		return []SymbolRootRecord{}
	}
	type key struct {
		uid      string
		category string
		kind     string
	}
	seen := make(map[key]int, len(in))
	out := make([]SymbolRootRecord, 0, len(in))
	for _, r := range in {
		if r.UID == "" || r.Category == "" || r.Kind == "" {
			continue
		}
		r.Path = normalizeRelPath(r.Path)
		k := key{uid: r.UID, category: r.Category, kind: r.Kind}
		if idx, dup := seen[k]; dup {
			if out[idx].Framework == "" && r.Framework != "" {
				out[idx].Framework = r.Framework
			}
			if out[idx].Detail == "" && r.Detail != "" {
				out[idx].Detail = r.Detail
			}
			continue
		}
		seen[k] = len(out)
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].UID != out[j].UID {
			return out[i].UID < out[j].UID
		}
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Framework < out[j].Framework
	})
	return out
}
