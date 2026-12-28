// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"path"
	"regexp"
	"strings"
)

var (
	// TypeScript / JavaScript patterns.
	reJSImportFrom  = regexp.MustCompile(`^\s*import\s+(?:type\s+)?(.+?)\s+from\s+['"]([^'"]+)['"]`)
	reJSRequire     = regexp.MustCompile(`(?:const|let|var)\s+(?:(\w+)|\{([^}]+)\})\s*=\s*require\(\s*['"]([^'"]+)['"]\s*\)`)
	reJSFunc        = regexp.MustCompile(`^\s*(export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][A-Za-z0-9_$]*)\s*\(`)
	reJSArrowFunc   = regexp.MustCompile(`^\s*(export\s+)?(?:const|let|var)\s+([A-Za-z_$][A-Za-z0-9_$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][A-Za-z0-9_$]*)\s*=>`)
	reJSClass       = regexp.MustCompile(`^\s*(export\s+)?(?:default\s+)?(?:abstract\s+)?(class|interface)\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:<[^>]*>)?(?:\s+extends\s+([^{]+?))?(?:\s+implements\s+([^{]+?))?\s*\{`)
	reJSTypeAlias   = regexp.MustCompile(`^\s*(export\s+)?type\s+([A-Za-z_$][A-Za-z0-9_$]*)(?:<[^>]*>)?\s*=`)
	reJSMethod      = regexp.MustCompile(`^\s*(?:(?:public|private|protected|static|async|readonly|override|get|set)\s+)*([A-Za-z_$][A-Za-z0-9_$]*)\s*\([^)]*\)\s*(?::[^{;]+)?\{`)
	reNamedImportAs = regexp.MustCompile(`([A-Za-z_$][A-Za-z0-9_$]*)(?:\s+as\s+([A-Za-z_$][A-Za-z0-9_$]*))?`)

	// Python patterns.
	rePyImport     = regexp.MustCompile(`^\s*import\s+([A-Za-z0-9_.]+)(?:\s+as\s+([A-Za-z0-9_]+))?`)
	rePyFromImport = regexp.MustCompile(`^\s*from\s+([.A-Za-z0-9_]+)\s+import\s+(.+)`)
	rePyClass      = regexp.MustCompile(`^\s*class\s+([A-Za-z_][A-Za-z0-9_]*)(?:\(([^)]*)\))?\s*:`)
	rePyDef        = regexp.MustCompile(`^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
)

func extractLexicalFile(base extractedFile, src []byte) extractedFile {
	rawLines := strings.Split(string(src), "\n")
	cleanLines := stripCommentsAndStrings(src, base.Language)
	uids := newUIDAllocator()
	isTest := isLexicalTestFile(base.Path, base.Language)

	switch base.Language {
	case "typescript", "javascript":
		extractJSTS(&base, rawLines, cleanLines, uids, isTest)
	case "python":
		extractPython(&base, rawLines, cleanLines, uids, isTest)
	case "rust":
		extractRust(&base, rawLines, cleanLines, uids, isTest)
	case "ruby":
		extractRuby(&base, rawLines, cleanLines, uids, isTest)
	default:
		extractGeneralBraceLang(&base, rawLines, cleanLines, uids, isTest)
	}

	for _, node := range base.Nodes {
		if node.Kind == "function" || node.Kind == "method" {
			scanBodyCalls(&base, cleanLines, node)
		}
	}

	finalizeLexicalRefs(&base)
	base.RawRefs = dedupRawRefs(base.RawRefs)
	return base
}

func finalizeLexicalRefs(out *extractedFile) {
	if len(out.RawRefs) == 0 {
		return
	}
	nodeReceiver := make(map[string]string, len(out.Nodes))
	for _, n := range out.Nodes {
		nodeReceiver[n.UID] = n.Receiver
	}
	var pendingSuper []pendingSuperCall
	kept := out.RawRefs[:0]
	for _, ref := range out.RawRefs {
		if ref.EdgeKind == EdgeKindCalls &&
			((ref.Qualifier == "super" && out.Language != "rust") ||
				(ref.Qualifier == "base" && out.Language == "csharp")) {
			pendingSuper = append(pendingSuper, pendingSuperCall{
				sourceUID: ref.SourceUID,
				receiver:  nodeReceiver[ref.SourceUID],
				origQual:  ref.Qualifier,
				target:    ref.TargetName,
				line:      ref.Line,
			})
			continue
		}
		kept = append(kept, ref)
	}
	out.RawRefs = kept
	finalizeExtractedRefs(out, pendingSuper, nil)
}

type lexicalContainer struct {
	name    string
	endLine int
	indent  int
}

func activeContainer(stack []lexicalContainer, lineNum int) string {
	for i := len(stack) - 1; i >= 0; i-- {
		if lineNum <= stack[i].endLine {
			return stack[i].name
		}
	}
	return ""
}

func popEndedContainers(stack []lexicalContainer, lineNum int) []lexicalContainer {
	for len(stack) > 0 && lineNum > stack[len(stack)-1].endLine {
		stack = stack[:len(stack)-1]
	}
	return stack
}

func extractJSTS(
	out *extractedFile,
	rawLines, cleanLines []string,
	uids *uidAllocator,
	isTest bool,
) {
	var classes []lexicalContainer
	for i, raw := range rawLines {
		lineNum := i + 1
		classes = popEndedContainers(classes, lineNum)
		clean := cleanLines[i]

		if m := reJSImportFrom.FindStringSubmatch(raw); m != nil {
			emitJSImports(out, m[1], m[2], lineNum)
			continue
		}
		if m := reJSRequire.FindStringSubmatch(raw); m != nil {
			emitJSImports(out, m[1]+m[2], m[3], lineNum)
			continue
		}

		if m := reJSClass.FindStringSubmatch(clean); m != nil {
			kind := m[2]
			name := m[3]
			endLine := findBraceBlockEnd(cleanLines, i)
			uid := uids.next(out.Path, kind, "", name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, kind, "", m[1] != "", isTest, lineNum, endLine, rawLines, i))
			emitInheritsList(out, uid, m[4], lineNum)
			emitInheritsList(out, uid, m[5], lineNum)
			classes = append(classes, lexicalContainer{name: name, endLine: endLine})
			continue
		}
		if m := reJSTypeAlias.FindStringSubmatch(clean); m != nil {
			name := m[2]
			endLine := lineNum
			if strings.Contains(clean, "{") {
				endLine = findBraceBlockEnd(cleanLines, i)
			}
			uid := uids.next(out.Path, "type", "", name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, "type", "", m[1] != "", isTest, lineNum, endLine, rawLines, i))
			continue
		}
		if m := reJSFunc.FindStringSubmatch(clean); m != nil {
			name := m[2]
			endLine := findBraceBlockEnd(cleanLines, i)
			uid := uids.next(out.Path, "function", "", name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, "function", "", m[1] != "", isTest, lineNum, endLine, rawLines, i))
			continue
		}
		if m := reJSArrowFunc.FindStringSubmatch(clean); m != nil {
			name := m[2]
			endLine := lineNum
			if strings.Contains(clean, "{") {
				endLine = findBraceBlockEnd(cleanLines, i)
			}
			uid := uids.next(out.Path, "function", "", name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, "function", "", m[1] != "", isTest, lineNum, endLine, rawLines, i))
			continue
		}
		if recv := activeContainer(classes, lineNum); recv != "" {
			if m := reJSMethod.FindStringSubmatch(clean); m != nil {
				name := m[1]
				if _, kw := lexicalKeywords[name]; !kw {
					endLine := findBraceBlockEnd(cleanLines, i)
					uid := uids.next(out.Path, "method", recv, name)
					out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, "method", recv, !strings.HasPrefix(name, "_"), isTest, lineNum, endLine, rawLines, i))
				}
			}
		}
	}
}

func emitJSImports(out *extractedFile, clause, importPath string, lineNum int) {
	clause = strings.TrimSpace(clause)
	out.RawRefs = append(out.RawRefs, extractedRawRef{
		SourceUID:  fileModuleUID(out.Path),
		SourcePath: out.Path,
		EdgeKind:   EdgeKindImports,
		TargetName: importPath,
		Qualifier:  defaultLexicalImportAlias(importPath),
		Line:       lineNum,
	})
	if strings.Contains(clause, "* as ") {
		parts := strings.Split(clause, "* as ")
		if len(parts) == 2 {
			alias := strings.TrimSpace(parts[1])
			if isIdentifier(alias) {
				out.RawRefs = append(out.RawRefs, extractedRawRef{
					SourceUID:  fileModuleUID(out.Path),
					SourcePath: out.Path,
					EdgeKind:   EdgeKindImports,
					TargetName: importPath,
					Qualifier:  alias,
					Line:       lineNum,
				})
			}
		}
		return
	}
	trimmed := strings.Trim(clause, "{} ")
	for _, part := range strings.Split(trimmed, ",") {
		part = strings.TrimSpace(part)
		if m := reNamedImportAs.FindStringSubmatch(part); m != nil {
			alias := m[1]
			if m[2] != "" {
				alias = m[2]
			}
			if isIdentifier(alias) {
				out.RawRefs = append(out.RawRefs, extractedRawRef{
					SourceUID:  fileModuleUID(out.Path),
					SourcePath: out.Path,
					EdgeKind:   EdgeKindImports,
					TargetName: importPath,
					Qualifier:  alias,
					Line:       lineNum,
				})
			}
		}
	}
}

func extractPython(
	out *extractedFile,
	rawLines, cleanLines []string,
	uids *uidAllocator,
	isTest bool,
) {
	var classes []lexicalContainer
	for i, raw := range rawLines {
		lineNum := i + 1
		classes = popEndedContainers(classes, lineNum)
		clean := cleanLines[i]
		if strings.TrimSpace(clean) == "" {
			continue
		}

		if m := rePyImport.FindStringSubmatch(clean); m != nil {
			alias := m[2]
			if alias == "" {
				alias = defaultLexicalImportAlias(m[1])
			}
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID:  fileModuleUID(out.Path),
				SourcePath: out.Path,
				EdgeKind:   EdgeKindImports,
				TargetName: m[1],
				Qualifier:  alias,
				Line:       lineNum,
			})
			continue
		}
		if m := rePyFromImport.FindStringSubmatch(clean); m != nil {
			mod := m[1]
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID:  fileModuleUID(out.Path),
				SourcePath: out.Path,
				EdgeKind:   EdgeKindImports,
				TargetName: mod,
				Qualifier:  defaultLexicalImportAlias(mod),
				Line:       lineNum,
			})
			for _, item := range strings.Split(m[2], ",") {
				item = strings.TrimSpace(strings.Trim(item, "()"))
				if nm := reNamedImportAs.FindStringSubmatch(item); nm != nil {
					alias := nm[1]
					if nm[2] != "" {
						alias = nm[2]
					}
					if isIdentifier(alias) {
						out.RawRefs = append(out.RawRefs, extractedRawRef{
							SourceUID:  fileModuleUID(out.Path),
							SourcePath: out.Path,
							EdgeKind:   EdgeKindImports,
							TargetName: mod,
							Qualifier:  alias,
							Line:       lineNum,
						})
					}
				}
			}
			continue
		}

		if m := rePyClass.FindStringSubmatch(clean); m != nil {
			name := m[1]
			endLine := findIndentBlockEnd(rawLines, cleanLines, i)
			uid := uids.next(out.Path, "class", "", name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, "class", "", !strings.HasPrefix(name, "_"), isTest, lineNum, endLine, rawLines, i))
			emitInheritsList(out, uid, m[2], lineNum)
			classes = append(classes, lexicalContainer{name: name, endLine: endLine, indent: leadingIndent(raw)})
			continue
		}
		if m := rePyDef.FindStringSubmatch(clean); m != nil {
			name := m[1]
			endLine := findIndentBlockEnd(rawLines, cleanLines, i)
			indent := leadingIndent(raw)
			recv := ""
			kind := "function"
			for k := len(classes) - 1; k >= 0; k-- {
				if lineNum <= classes[k].endLine && indent > classes[k].indent {
					recv = classes[k].name
					kind = "method"
					break
				}
			}
			uid := uids.next(out.Path, kind, recv, name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, kind, recv, !strings.HasPrefix(name, "_"), isTest, lineNum, endLine, rawLines, i))
		}
	}
}

func buildLexicalNode(
	out *extractedFile,
	uid, name, kind, receiver string,
	exported, isTest bool,
	startLine, endLine int,
	rawLines []string,
	lineIdx int,
) extractedNode {
	sig := strings.TrimSpace(rawLines[lineIdx])
	if len(sig) > 200 {
		sig = sig[:200]
	}
	if dec := collectPrecedingDecorators(rawLines, lineIdx); dec != "" {
		sig = dec + " " + sig
	}
	return extractedNode{
		UID:        uid,
		Path:       out.Path,
		Name:       name,
		Qualified:  qualifiedSymbolName(out.ModulePath, receiver, name),
		Kind:       kind,
		Language:   out.Language,
		Extractor:  ExtractorLexical,
		Exported:   exported,
		IsTest:     isTest,
		StartLine:  startLine,
		EndLine:    max(startLine, endLine),
		Signature:  sig,
		Receiver:   receiver,
		ModulePath: out.ModulePath,
	}
}

func emitInheritsList(out *extractedFile, sourceUID, clause string, lineNum int) {
	if strings.TrimSpace(clause) == "" {
		return
	}
	for _, baseName := range splitBaseTypeNames(clause) {
		out.RawRefs = append(out.RawRefs, extractedRawRef{
			SourceUID:  sourceUID,
			SourcePath: out.Path,
			EdgeKind:   EdgeKindInherits,
			TargetName: baseName,
			Line:       lineNum,
		})
	}
}

func normalizeLexicalTypeKind(raw string) string {
	switch raw {
	case "protocol", "trait":
		return "interface"
	case "enum", "object":
		return "type"
	default:
		return raw
	}
}

func stripJSTSSourceExt(s string) (stem, ext string, ok bool) {
	rawExt := path.Ext(s)
	if rawExt == "" {
		return s, "", false
	}
	lowerExt := strings.ToLower(rawExt)
	switch lowerExt {
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts":
		stem = strings.TrimSuffix(s, rawExt)
		if stem == "" || strings.HasSuffix(stem, "/") || strings.HasSuffix(stem, ".") {
			return s, "", false
		}
		return stem, lowerExt, true
	default:
		return s, "", false
	}
}

// defaultLexicalImportAlias derives the default qualifier for an import path.
// JS/TS source extensions are stripped only on slash-containing paths so both
// this helper and normalizeLexicalImportPath preserve slash-free package names
// (e.g. "highlight.js") and dot-delimited non-JS modules ("analytics.ts").
func defaultLexicalImportAlias(importPath string) string {
	cleaned := strings.TrimSpace(importPath)
	cleaned = strings.TrimSuffix(cleaned, ";")
	cleaned = strings.NewReplacer("::", "/", "\\", "/").Replace(cleaned)
	var strippedJSTS bool
	if strings.Contains(cleaned, "/") {
		cleaned, _, strippedJSTS = stripJSTSSourceExt(cleaned)
	} else {
		cleaned = strings.ReplaceAll(cleaned, ".", "/")
	}
	cleaned = strings.Trim(cleaned, "/")
	if cleaned == "" {
		return ""
	}
	base := path.Base(cleaned)
	if !strippedJSTS {
		if ext := path.Ext(base); ext != "" {
			base = strings.TrimSuffix(base, ext)
		}
	}
	if base == "" || base == "." || base == ".." || base == "/" {
		return ""
	}
	return base
}

func isLexicalTestFile(relPath, lang string) bool {
	lower := strings.ToLower(relPath)
	base := path.Base(lower)
	if strings.Contains(lower, "/__tests__/") || strings.Contains(lower, "/tests/") || strings.Contains(lower, "/test/") {
		return true
	}
	switch lang {
	case "python":
		return strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")
	case "typescript", "javascript":
		return strings.Contains(base, ".test.") || strings.Contains(base, ".spec.")
	case "ruby":
		return strings.HasSuffix(base, "_spec.rb") || strings.HasSuffix(base, "_test.rb")
	default:
		return strings.Contains(base, "test.") || strings.HasSuffix(strings.TrimSuffix(base, path.Ext(base)), "_test") ||
			strings.HasSuffix(strings.TrimSuffix(base, path.Ext(base)), "test")
	}
}
