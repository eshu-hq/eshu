// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"regexp"
	"strings"
)

var reCallSite = regexp.MustCompile(`(?:([A-Za-z_][A-Za-z0-9_]*)\s*(?:\.|::|->)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\(`)

var lexicalKeywords = makeKeywordSet(
	"if else elif for while switch case catch except finally return yield throw raise new " +
		"delete typeof instanceof sizeof alignof def class function fn func fun struct interface " +
		"enum trait impl module import from export require include using namespace package async " +
		"await with as in is not and or assert super this self match loop when guard defer do try " +
		"print println len range list dict set tuple str int float bool type object void",
)

func makeKeywordSet(words string) map[string]struct{} {
	set := make(map[string]struct{})
	for w := range strings.FieldsSeq(words) {
		set[w] = struct{}{}
	}
	return set
}

var (
	commonCallKeywords = makeKeywordSet("if else for while do switch case try catch finally return throw yield await new delete typeof sizeof super this self")
	jstsCallKeywords   = makeKeywordSet("if else for while do switch case try catch finally return throw yield await new delete typeof instanceof void in with super this function class import export async debugger")
	langCallKeywords   = map[string]map[string]struct{}{
		"javascript": jstsCallKeywords,
		"typescript": jstsCallKeywords,
		"python":     makeKeywordSet("if else elif for while try except finally return yield raise assert with await async and or not in is as from import def class lambda del pass break continue global nonlocal super self"),
		"rust":       makeKeywordSet("if else for while loop match return break continue yield await async unsafe move in as where fn struct enum trait impl mod use super self Self"),
		"ruby":       makeKeywordSet("if unless else elsif case when while until for do begin rescue ensure return yield break next redo retry super self and or not in def class module"),
		"java":       makeKeywordSet("if else for while do switch case try catch finally return throw yield new instanceof assert synchronized super this class interface enum import package"),
		"php":        makeKeywordSet("if else elseif for foreach while do switch case match try catch finally return throw yield new instanceof isset unset empty eval echo print include include_once require require_once array list fn function class interface trait enum namespace use self parent static this"),
		"c":          makeKeywordSet("if else for while do switch case return goto sizeof alignof _Alignof typeof struct enum union typedef"),
		"cpp":        makeKeywordSet("if else for while do switch case try catch return throw goto new delete sizeof alignof typeof typeid decltype noexcept co_await co_return co_yield this class struct enum union namespace using typedef static_cast dynamic_cast const_cast reinterpret_cast"),
		"csharp":     makeKeywordSet("if else for foreach while do switch case try catch finally return throw yield await new typeof sizeof nameof default is as in lock using fixed checked unchecked this base class struct interface enum namespace"),
		"kotlin":     makeKeywordSet("if else for while do when try catch finally return throw is in as typeof super this fun class interface object package import"),
		"swift":      makeKeywordSet("if else guard for while repeat switch case do try catch defer return throw await in is as where super self Self func class struct enum protocol import"),
	}
)

func isCallKeyword(lang, target string) bool {
	if table, ok := langCallKeywords[strings.ToLower(strings.TrimSpace(lang))]; ok {
		_, kw := table[target]
		return kw
	}
	_, kw := commonCallKeywords[target]
	return kw
}

// stripCommentsAndStrings replaces comment and string literal contents with
// spaces while preserving exact line breaks so brace counting and call regexes
// operate only on executable code tokens.
func stripCommentsAndStrings(src []byte, lang string) []string {
	hashComment := lang == "python" || lang == "ruby" || lang == "php"
	slashComment := lang != "python" && lang != "ruby"

	out := make([]byte, len(src))
	inLineComment := false
	inBlockComment := false
	var quote byte
	tripleQuote := false

	for i := 0; i < len(src); i++ {
		ch := src[i]
		if ch == '\n' {
			out[i] = '\n'
			inLineComment = false
			if quote != 0 && !tripleQuote && quote != '`' {
				quote = 0
			}
			continue
		}
		if inLineComment {
			out[i] = ' '
			continue
		}
		if inBlockComment {
			if ch == '*' && i+1 < len(src) && src[i+1] == '/' {
				out[i] = ' '
				out[i+1] = ' '
				i++
				inBlockComment = false
			} else {
				out[i] = ' '
			}
			continue
		}
		if quote != 0 {
			out[i] = ' '
			if ch == '\\' && i+1 < len(src) && src[i+1] != '\n' {
				out[i+1] = ' '
				i++
				continue
			}
			if tripleQuote && ch == quote && i+2 < len(src) && src[i+1] == quote && src[i+2] == quote {
				out[i+1] = ' '
				out[i+2] = ' '
				i += 2
				quote = 0
				tripleQuote = false
				continue
			}
			if !tripleQuote && ch == quote {
				quote = 0
			}
			continue
		}

		if hashComment && ch == '#' {
			inLineComment = true
			out[i] = ' '
			continue
		}
		if slashComment && ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				inLineComment = true
				out[i] = ' '
				out[i+1] = ' '
				i++
				continue
			}
			if src[i+1] == '*' {
				inBlockComment = true
				out[i] = ' '
				out[i+1] = ' '
				i++
				continue
			}
		}
		if ch == '"' || ch == '\'' || ch == '`' {
			quote = ch
			tripleQuote = lang == "python" && ch != '`' && i+2 < len(src) && src[i+1] == ch && src[i+2] == ch
			out[i] = ' '
			if tripleQuote {
				out[i+1] = ' '
				out[i+2] = ' '
				i += 2
			}
			continue
		}
		out[i] = ch
	}

	return strings.Split(string(out), "\n")
}

func findBraceBlockEnd(cleanLines []string, startIdx int) int {
	depth := 0
	opened := false
	for i := startIdx; i < len(cleanLines); i++ {
		line := cleanLines[i]
		for j := 0; j < len(line); j++ {
			switch line[j] {
			case '{':
				depth++
				opened = true
			case '}':
				if opened {
					depth--
					if depth <= 0 {
						return i + 1
					}
				}
			case ';':
				if !opened && i == startIdx {
					return i + 1
				}
			}
		}
		if !opened && i-startIdx >= 4 {
			return startIdx + 1
		}
	}
	return len(cleanLines)
}

func findIndentBlockEnd(rawLines, cleanLines []string, startIdx int) int {
	baseIndent := leadingIndent(rawLines[startIdx])
	lastNonBlank := startIdx
	for i := startIdx + 1; i < len(cleanLines); i++ {
		trimmed := strings.TrimSpace(cleanLines[i])
		if trimmed == "" {
			continue
		}
		ind := leadingIndent(rawLines[i])
		if ind <= baseIndent {
			return lastNonBlank + 1
		}
		lastNonBlank = i
	}
	return lastNonBlank + 1
}

var (
	reRubyBlockOpen = regexp.MustCompile(`\b(?:class|module|def|if|unless|case|while|until|begin|for)\b|\bdo\b`)
	reRubyBlockEnd  = regexp.MustCompile(`\bend\b`)
)

func findRubyBlockEnd(cleanLines []string, startIdx int) int {
	depth := 0
	for i := startIdx; i < len(cleanLines); i++ {
		line := strings.TrimSpace(cleanLines[i])
		if line == "" {
			continue
		}
		opens := len(reRubyBlockOpen.FindAllStringIndex(line, -1))
		closes := len(reRubyBlockEnd.FindAllStringIndex(line, -1))
		depth += opens - closes
		if depth <= 0 {
			return i + 1
		}
	}
	return len(cleanLines)
}

func leadingIndent(line string) int {
	count := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			count++
		case '\t':
			count += 4
		default:
			return count
		}
	}
	return count
}

func collectPrecedingDecorators(rawLines []string, idx int) string {
	var decs []string
	for i := idx - 1; i >= 0 && idx-i <= 6; i-- {
		trimmed := strings.TrimSpace(rawLines[i])
		if trimmed == "" {
			break
		}
		if strings.HasPrefix(trimmed, "@") || strings.HasPrefix(trimmed, "#[") ||
			(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
			decs = append([]string{trimmed}, decs...)
			continue
		}
		break
	}
	return strings.Join(decs, " ")
}

func scanBodyCalls(out *extractedFile, cleanLines []string, node extractedNode) {
	startIdx, endIdx := max(0, node.StartLine-1), min(len(cleanLines), node.EndLine)
	for i := startIdx; i < endIdx; i++ {
		line := cleanLines[i]
		for _, idx := range reCallSite.FindAllStringSubmatchIndex(line, -1) {
			qualifier, target := "", line[idx[4]:idx[5]]
			if idx[2] >= 0 {
				qualifier = line[idx[2]:idx[3]]
			} else if pre := strings.TrimRight(line[:idx[4]], " \t"); (strings.HasSuffix(pre, ".") && !strings.HasSuffix(pre, "..")) || strings.HasSuffix(pre, "->") {
				qualifier = "*"
			}
			if target == "" || (qualifier == "" && isCallKeyword(out.Language, target)) {
				continue
			}
			// Skip the declaration signature itself on start line.
			if i+1 == node.StartLine && target == node.Name && qualifier == "" {
				continue
			}
			if qualifier == "this" || qualifier == "self" {
				qualifier = node.Receiver
			}
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID: node.UID, SourcePath: out.Path, EdgeKind: EdgeKindCalls,
				TargetName: target, Qualifier: qualifier, Line: i + 1,
			})
		}
	}
}

func splitBaseTypeNames(raw string) []string {
	cleaned := strings.NewReplacer("<", " ", ">", " ", "(", " ", ")", " ").Replace(raw)
	parts := strings.Split(cleaned, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		fields := strings.Fields(strings.TrimSpace(p))
		if len(fields) == 0 {
			continue
		}
		candidate := fields[len(fields)-1]
		if idx := strings.LastIndexAny(candidate, ".:"); idx >= 0 {
			candidate = candidate[idx+1:]
		}
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || candidate == "object" || candidate == "ABC" {
			continue
		}
		if isIdentifier(candidate) {
			out = append(out, candidate)
		}
	}
	return out
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && (i == 0 || !isDigit) {
			return false
		}
	}
	return true
}

type pendingSuperCall struct {
	sourceUID, receiver, origQual, baseHint, target string
	line                                            int
}

type pendingCtorCall struct {
	sourceUID, namespaceQual, ctorName string
	line                               int
}

type fileRefIndex struct {
	nodeByUID         map[string]extractedNode
	typeNodesByName   map[string][]extractedNode
	classNodesByName  map[string][]extractedNode
	methodsByReceiver map[string]map[string]bool
	inheritsBySource  map[string][]string
	fileImportQuals   map[string]bool
}

func buildFileRefIndex(out *extractedFile) fileRefIndex {
	idx := fileRefIndex{
		nodeByUID:         make(map[string]extractedNode, len(out.Nodes)),
		typeNodesByName:   make(map[string][]extractedNode),
		classNodesByName:  make(map[string][]extractedNode),
		methodsByReceiver: make(map[string]map[string]bool),
		inheritsBySource:  make(map[string][]string),
		fileImportQuals:   make(map[string]bool),
	}
	for _, n := range out.Nodes {
		idx.nodeByUID[n.UID] = n
		switch n.Kind {
		case "class":
			idx.typeNodesByName[n.Name] = append(idx.typeNodesByName[n.Name], n)
			idx.classNodesByName[n.Name] = append(idx.classNodesByName[n.Name], n)
		case "struct", "interface", "type":
			idx.typeNodesByName[n.Name] = append(idx.typeNodesByName[n.Name], n)
		case "method":
			if n.Receiver != "" {
				if idx.methodsByReceiver[n.Receiver] == nil {
					idx.methodsByReceiver[n.Receiver] = make(map[string]bool)
				}
				idx.methodsByReceiver[n.Receiver][n.Name] = true
			}
		}
	}
	for _, r := range out.RawRefs {
		switch r.EdgeKind {
		case EdgeKindInherits:
			if r.SourceUID != "" && r.TargetName != "" {
				idx.inheritsBySource[r.SourceUID] = appendUniqueString(idx.inheritsBySource[r.SourceUID], r.TargetName)
			}
		case EdgeKindImports:
			if r.Qualifier != "" && r.Qualifier != "_" {
				idx.fileImportQuals[r.Qualifier] = true
			}
		}
	}
	return idx
}

func (idx fileRefIndex) findAncestorMethodOwners(selfName string, startBases []string, method string, classesOnly bool) []string {
	visited := map[string]bool{selfName: true}
	queue := append([]string(nil), startBases...)
	var owners []string
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == "" || visited[cur] {
			continue
		}
		visited[cur] = true
		nodes := idx.typeNodesByName[cur]
		if classesOnly {
			nodes = idx.classNodesByName[cur]
			if len(nodes) != 1 {
				continue
			}
		}
		if idx.methodsByReceiver[cur][method] {
			owners = append(owners, cur)
			continue
		}
		for _, tn := range nodes {
			queue = append(queue, idx.inheritsBySource[tn.UID]...)
		}
	}
	return owners
}

func (idx fileRefIndex) resolveSuperCallQualifier(pc pendingSuperCall) (string, bool) {
	srcNode := idx.nodeByUID[pc.sourceUID]
	fallbackQual := pc.origQual
	if pc.baseHint != "" {
		fallbackQual = pc.baseHint
	}
	if pc.receiver != "" && len(idx.typeNodesByName[pc.receiver]) == 1 {
		directBases := idx.inheritsBySource[idx.typeNodesByName[pc.receiver][0].UID]
		startBases := directBases
		if pc.baseHint != "" {
			startBases = []string{pc.baseHint}
		}
		matching := idx.findAncestorMethodOwners(pc.receiver, startBases, pc.target, false)
		if len(matching) == 1 {
			return matching[0], true
		}
		if len(matching) > 1 {
			if pc.baseHint == "" {
				var classMatches []string
				for _, m := range matching {
					if len(idx.classNodesByName[m]) == 1 {
						classMatches = append(classMatches, m)
					}
				}
				if len(classMatches) == 1 {
					return classMatches[0], true
				}
			}
			return "", false
		}
		if pc.baseHint == "" && len(directBases) == 1 {
			fallbackQual = directBases[0]
		}
	}
	if pc.target == srcNode.Name || (pc.receiver != "" && idx.methodsByReceiver[pc.receiver][pc.target]) {
		return "", false
	}
	return fallbackQual, true
}

func finalizeExtractedRefs(out *extractedFile, pendingSuper []pendingSuperCall, pendingCtor []pendingCtorCall) {
	if len(pendingSuper) == 0 && len(pendingCtor) == 0 {
		return
	}
	idx := buildFileRefIndex(out)
	for _, pc := range pendingSuper {
		if qual, emit := idx.resolveSuperCallQualifier(pc); emit {
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID: pc.sourceUID, SourcePath: out.Path, EdgeKind: EdgeKindCalls,
				TargetName: pc.target, Qualifier: qual, Line: pc.line,
			})
		}
	}
	for _, pc := range pendingCtor {
		if qual := idx.resolvePendingCtorQualifier(pc); qual != "" {
			out.RawRefs = append(out.RawRefs, extractedRawRef{
				SourceUID: pc.sourceUID, SourcePath: out.Path, EdgeKind: EdgeKindCalls,
				TargetName: "constructor", Qualifier: qual, Line: pc.line,
			})
		}
	}
}

func (idx fileRefIndex) resolvePendingCtorQualifier(pc pendingCtorCall) string {
	if pc.namespaceQual != "" {
		if idx.fileImportQuals[pc.namespaceQual] {
			return pc.namespaceQual + "." + pc.ctorName
		}
		return ""
	}
	classes := idx.classNodesByName[pc.ctorName]
	if len(classes) == 1 {
		if idx.methodsByReceiver[pc.ctorName]["constructor"] {
			return pc.ctorName
		}
		owners := idx.findAncestorMethodOwners(pc.ctorName, idx.inheritsBySource[classes[0].UID], "constructor", true)
		if len(owners) == 1 {
			return owners[0]
		}
		return ""
	}
	if len(classes) == 0 && idx.fileImportQuals[pc.ctorName] {
		return pc.ctorName
	}
	return ""
}
