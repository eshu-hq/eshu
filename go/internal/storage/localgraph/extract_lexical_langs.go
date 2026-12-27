// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"regexp"
	"strings"
)

var (
	// Rust patterns.
	reRsUse  = regexp.MustCompile(`^\s*(?:pub\s+)?use\s+([^;]+);`)
	reRsFn   = regexp.MustCompile(`^\s*(pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?fn\s+([A-Za-z_][A-Za-z0-9_]*)`)
	reRsType = regexp.MustCompile(`^\s*(pub(?:\([^)]*\))?\s+)?(struct|enum|trait|type)\s+([A-Za-z_][A-Za-z0-9_]*)(?:<[^>]*>)?(?:\s*:\s*([^{;]+))?`)
	reRsImpl = regexp.MustCompile(`^\s*impl(?:<[^>]*>)?\s+(?:([A-Za-z_][A-Za-z0-9_:]*)(?:<[^>]*>)?\s+for\s+)?([A-Za-z_][A-Za-z0-9_]*)`)

	// Ruby patterns.
	reRbRequire = regexp.MustCompile(`^\s*require(?:_relative)?\s+['"]([^'"]+)['"]`)
	reRbClass   = regexp.MustCompile(`^\s*(class|module)\s+([A-Za-z_][A-Za-z0-9_:]*)(?:\s*<\s*([A-Za-z_][A-Za-z0-9_:]*))?`)
	reRbDef     = regexp.MustCompile(`^\s*def\s+(?:self\.)?([A-Za-z_][A-Za-z0-9_!?=]*)`)

	// General brace-language patterns (Java, C#, Kotlin, Swift, PHP, C/C++).
	reGenImport    = regexp.MustCompile(`^\s*(?:import|using|use)\s+(?:static\s+)?([^;]+);?`)
	reCInclude     = regexp.MustCompile(`^\s*#include\s+[<"]([^>"]+)[>"]`)
	reGenTypeDecl  = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|open|final|abstract|static|sealed|data|partial|export)\s+)*(class|interface|struct|enum|trait|protocol|object)\s+([A-Za-z_][A-Za-z0-9_]*)(?:<[^>]*>)?(?:\s*(?:extends|:)\s*([^{;]+?))?(?:\s+implements\s+([^{;]+?))?\s*[{;]`)
	reGenKeywordFn = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|open|final|abstract|static|override|suspend|async|inline|mutating)\s+)*(?:func|fun|function)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?:<[^>]*>)?\s*\(`)
	reGenTypedFn   = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|final|virtual|override|async|inline|extern|const|synchronized)\s+)*[A-Za-z_][A-Za-z0-9_:<>*&\[\]?,\s]*\s+([A-Za-z_][A-Za-z0-9_]*)\s*\([^;]*\)\s*(?:const\s*)?(?:throws\s+[^{]+)?\{`)
)

func extractRust(
	out *extractedFile,
	rawLines, cleanLines []string,
	uids *uidAllocator,
	isTest bool,
) {
	var impls []lexicalContainer
	for i, clean := range cleanLines {
		lineNum := i + 1
		impls = popEndedContainers(impls, lineNum)

		if m := reRsUse.FindStringSubmatch(clean); m != nil {
			impPath := strings.TrimSpace(m[1])
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID:  fileModuleUID(out.Path),
				SourcePath: out.Path,
				EdgeKind:   EdgeKindImports,
				TargetName: impPath,
				Qualifier:  defaultLexicalImportAlias(impPath),
				Line:       lineNum,
			})
			continue
		}
		if m := reRsImpl.FindStringSubmatch(clean); m != nil {
			endLine := findBraceBlockEnd(cleanLines, i)
			targetType := m[2]
			if m[1] != "" {
				traitName := m[1]
				if idx := strings.LastIndex(traitName, "::"); idx >= 0 {
					traitName = traitName[idx+2:]
				}
				out.RawRefs = append(out.RawRefs, extractedRawRef{
					SourceUID:  fileModuleUID(out.Path),
					SourcePath: out.Path,
					EdgeKind:   EdgeKindInherits,
					TargetName: traitName,
					Line:       lineNum,
				})
			}
			impls = append(impls, lexicalContainer{name: targetType, endLine: endLine})
			continue
		}
		if m := reRsType.FindStringSubmatch(clean); m != nil {
			kind := m[2]
			switch kind {
			case "trait":
				kind = "interface"
			case "enum":
				kind = "type"
			}
			name := m[3]
			endLine := findBraceBlockEnd(cleanLines, i)
			uid := uids.next(out.Path, kind, "", name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, kind, "", m[1] != "", isTest, lineNum, endLine, rawLines, i))
			emitInheritsList(out, uid, m[4], lineNum)
			continue
		}
		if m := reRsFn.FindStringSubmatch(clean); m != nil {
			name := m[2]
			endLine := findBraceBlockEnd(cleanLines, i)
			recv := activeContainer(impls, lineNum)
			kind := "function"
			if recv != "" {
				kind = "method"
			}
			uid := uids.next(out.Path, kind, recv, name)
			node := buildLexicalNode(out, uid, name, kind, recv, m[1] != "", isTest, lineNum, endLine, rawLines, i)
			if strings.Contains(node.Signature, "#[test]") {
				node.IsTest = true
			}
			out.Nodes = append(out.Nodes, node)
		}
	}
}

func extractRuby(
	out *extractedFile,
	rawLines, cleanLines []string,
	uids *uidAllocator,
	isTest bool,
) {
	var containers []lexicalContainer
	for i, raw := range rawLines {
		lineNum := i + 1
		containers = popEndedContainers(containers, lineNum)
		clean := cleanLines[i]

		if m := reRbRequire.FindStringSubmatch(raw); m != nil {
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID:  fileModuleUID(out.Path),
				SourcePath: out.Path,
				EdgeKind:   EdgeKindImports,
				TargetName: m[1],
				Qualifier:  defaultLexicalImportAlias(m[1]),
				Line:       lineNum,
			})
			continue
		}
		if m := reRbClass.FindStringSubmatch(clean); m != nil {
			kind := m[1]
			name := m[2]
			endLine := findRubyBlockEnd(cleanLines, i)
			uid := uids.next(out.Path, kind, "", name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, kind, "", true, isTest, lineNum, endLine, rawLines, i))
			emitInheritsList(out, uid, m[3], lineNum)
			containers = append(containers, lexicalContainer{name: name, endLine: endLine})
			continue
		}
		if m := reRbDef.FindStringSubmatch(clean); m != nil {
			name := m[1]
			endLine := findRubyBlockEnd(cleanLines, i)
			recv := activeContainer(containers, lineNum)
			kind := "function"
			if recv != "" {
				kind = "method"
			}
			uid := uids.next(out.Path, kind, recv, name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, kind, recv, !strings.HasPrefix(name, "_"), isTest, lineNum, endLine, rawLines, i))
		}
	}
}

func extractGeneralBraceLang(
	out *extractedFile,
	rawLines, cleanLines []string,
	uids *uidAllocator,
	isTest bool,
) {
	var containers []lexicalContainer
	for i, raw := range rawLines {
		lineNum := i + 1
		containers = popEndedContainers(containers, lineNum)
		clean := cleanLines[i]

		if m := reCInclude.FindStringSubmatch(raw); m != nil {
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID:  fileModuleUID(out.Path),
				SourcePath: out.Path,
				EdgeKind:   EdgeKindImports,
				TargetName: m[1],
				Qualifier:  defaultLexicalImportAlias(m[1]),
				Line:       lineNum,
			})
			continue
		}
		if m := reGenImport.FindStringSubmatch(clean); m != nil {
			impPath := strings.TrimSpace(m[1])
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID:  fileModuleUID(out.Path),
				SourcePath: out.Path,
				EdgeKind:   EdgeKindImports,
				TargetName: impPath,
				Qualifier:  defaultLexicalImportAlias(impPath),
				Line:       lineNum,
			})
			continue
		}

		if m := reGenTypeDecl.FindStringSubmatch(clean); m != nil {
			kind := normalizeLexicalTypeKind(m[1])
			name := m[2]
			endLine := findBraceBlockEnd(cleanLines, i)
			exported := !strings.Contains(clean, "private ") && !strings.Contains(clean, "fileprivate ")
			uid := uids.next(out.Path, kind, "", name)
			out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, name, kind, "", exported, isTest, lineNum, endLine, rawLines, i))
			emitInheritsList(out, uid, m[3], lineNum)
			emitInheritsList(out, uid, m[4], lineNum)
			containers = append(containers, lexicalContainer{name: name, endLine: endLine})
			continue
		}

		var fnName string
		if m := reGenKeywordFn.FindStringSubmatch(clean); m != nil {
			fnName = m[1]
		} else if m := reGenTypedFn.FindStringSubmatch(clean); m != nil {
			fnName = m[1]
		}
		if fnName != "" {
			if _, kw := lexicalKeywords[fnName]; !kw {
				recv := activeContainer(containers, lineNum)
				kind := "function"
				if recv != "" {
					kind = "method"
				}
				endLine := findBraceBlockEnd(cleanLines, i)
				exported := !strings.Contains(clean, "private ") && !strings.HasPrefix(fnName, "_")
				uid := uids.next(out.Path, kind, recv, fnName)
				out.Nodes = append(out.Nodes, buildLexicalNode(out, uid, fnName, kind, recv, exported, isTest, lineNum, endLine, rawLines, i))
			}
		}
	}
}
