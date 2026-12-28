// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build cgo

package localgraph

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"unsafe"

	tree_sitter_swift "github.com/indigo-net/Brf.it/pkg/parser/treesitter/grammars/swift"
	tree_sitter_kotlin "github.com/tree-sitter-grammars/tree-sitter-kotlin/bindings/go"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	tree_sitter_c_sharp "github.com/tree-sitter/tree-sitter-c-sharp/bindings/go"
	tree_sitter_c "github.com/tree-sitter/tree-sitter-c/bindings/go"
	tree_sitter_cpp "github.com/tree-sitter/tree-sitter-cpp/bindings/go"
	tree_sitter_java "github.com/tree-sitter/tree-sitter-java/bindings/go"
	tree_sitter_javascript "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	tree_sitter_php "github.com/tree-sitter/tree-sitter-php/bindings/go"
	tree_sitter_python "github.com/tree-sitter/tree-sitter-python/bindings/go"
	tree_sitter_ruby "github.com/tree-sitter/tree-sitter-ruby/bindings/go"
	tree_sitter_rust "github.com/tree-sitter/tree-sitter-rust/bindings/go"
	tree_sitter_typescript "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
)

const tsParserFreeListCapacity = 16

type tsLanguageLoader func() unsafe.Pointer

var tsGrammarLoaders = map[string]tsLanguageLoader{
	"typescript": tree_sitter_typescript.LanguageTypescript,
	"tsx":        tree_sitter_typescript.LanguageTSX,
	"javascript": tree_sitter_javascript.Language,
	"python":     tree_sitter_python.Language,
	"rust":       tree_sitter_rust.Language,
	"java":       tree_sitter_java.Language,
	"ruby":       tree_sitter_ruby.Language,
	"php":        tree_sitter_php.LanguagePHP,
	"c":          tree_sitter_c.Language,
	"cpp":        tree_sitter_cpp.Language,
	"csharp":     tree_sitter_c_sharp.Language,
	"kotlin":     tree_sitter_kotlin.Language,
	"swift":      tree_sitter_swift.Language,
}

type tsParserPool struct {
	mu        sync.Mutex
	languages map[string]*tree_sitter.Language
	freeLists map[string]chan *tree_sitter.Parser
}

var defaultTSPool = &tsParserPool{
	languages: make(map[string]*tree_sitter.Language),
	freeLists: make(map[string]chan *tree_sitter.Parser),
}

func nonGoExtractorForLanguage(lang string) string {
	if _, ok := tsGrammarLoaders[lang]; ok {
		return ExtractorTreeSitter
	}
	return ExtractorLexical
}

func tsGrammarKey(relPath, lang string) string {
	if lang == "typescript" && strings.ToLower(path.Ext(relPath)) == ".tsx" {
		return "tsx"
	}
	return lang
}

func (p *tsParserPool) language(key string) (*tree_sitter.Language, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if lang := p.languages[key]; lang != nil {
		return lang, nil
	}
	loader, ok := tsGrammarLoaders[key]
	if !ok {
		return nil, fmt.Errorf("unsupported tree-sitter grammar %q", key)
	}
	lang := tree_sitter.NewLanguage(loader())
	p.languages[key] = lang
	return lang, nil
}

func (p *tsParserPool) freeList(key string) chan *tree_sitter.Parser {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ch := p.freeLists[key]; ch != nil {
		return ch
	}
	ch := make(chan *tree_sitter.Parser, tsParserFreeListCapacity)
	p.freeLists[key] = ch
	return ch
}

func (p *tsParserPool) borrow(key string) (*tree_sitter.Parser, error) {
	lang, err := p.language(key)
	if err != nil {
		return nil, err
	}
	ch := p.freeList(key)
	select {
	case parser := <-ch:
		parser.Reset()
		return parser, nil
	default:
		parser := tree_sitter.NewParser()
		if err := parser.SetLanguage(lang); err != nil {
			parser.Close()
			return nil, fmt.Errorf("set tree-sitter language %q: %w", key, err)
		}
		return parser, nil
	}
}

func (p *tsParserPool) release(key string, parser *tree_sitter.Parser) {
	if parser == nil {
		return
	}
	p.mu.Lock()
	ch := p.freeLists[key]
	p.mu.Unlock()
	if ch == nil {
		parser.Close()
		return
	}
	parser.Reset()
	select {
	case ch <- parser:
	default:
		parser.Close()
	}
}

func extractTreeSitterFile(base extractedFile, src []byte) extractedFile {
	base.Extractor = ExtractorTreeSitter
	grammarKey := tsGrammarKey(base.Path, base.Language)
	parser, err := defaultTSPool.borrow(grammarKey)
	if err != nil {
		return base
	}
	defer defaultTSPool.release(grammarKey, parser)

	tree := parser.Parse(src, nil)
	if tree == nil {
		return base
	}
	defer tree.Close()

	root := tree.RootNode()
	if root == nil {
		return base
	}

	ext := &tsExtractor{
		out:    &base,
		src:    src,
		uids:   newUIDAllocator(),
		isTest: isLexicalTestFile(base.Path, base.Language),
	}

	switch base.Language {
	case "typescript", "javascript":
		ext.walkJSTS(root, "", "", false)
	case "python":
		ext.walkPython(root, "", "", "")
	case "rust":
		ext.walkRust(root, "", "")
	case "ruby":
		ext.walkRuby(root, "", "")
	case "java":
		ext.walkJava(root, "", "")
	case "php":
		ext.walkPHP(root, "", "")
	case "c", "cpp":
		ext.walkCCPP(root, "", "")
	case "csharp":
		ext.walkCSharp(root, "", "")
	case "kotlin":
		ext.walkKotlin(root, "", "")
	case "swift":
		ext.walkSwift(root, "", "")
	}

	ext.finalizeRefs()
	base.RawRefs = dedupRawRefs(base.RawRefs)
	return base
}

type tsExtractor struct {
	out               *extractedFile
	src               []byte
	uids              *uidAllocator
	isTest            bool
	pendingSuperCalls []pendingSuperCall
	pendingCtorCalls  []pendingCtorCall
}

func (e *tsExtractor) text(n *tree_sitter.Node) string {
	if n == nil {
		return ""
	}
	start := n.StartByte()
	end := n.EndByte()
	if end > uint(len(e.src)) || start > end {
		return ""
	}
	return string(e.src[start:end])
}

func tsStartLine(n *tree_sitter.Node) int {
	if n == nil {
		return 1
	}
	return int(n.StartPosition().Row) + 1
}

func tsEndLine(n *tree_sitter.Node) int {
	if n == nil {
		return 1
	}
	end := int(n.EndPosition().Row) + 1
	start := tsStartLine(n)
	if end < start {
		return start
	}
	return end
}

func (e *tsExtractor) signature(n *tree_sitter.Node, decorators string) string {
	dec := strings.Join(strings.Fields(decorators), " ")
	if len(dec) > 120 {
		dec = dec[:120]
	}
	raw := e.text(n)
	if raw == "" {
		return dec
	}
	// Trim body block so multi-line signatures stay compact and preserve parameters.
	switch e.out.Language {
	case "python":
		raw = trimPythonSignature(raw, n, e.src)
	case "ruby":
		raw = trimRubySignature(raw, n, e.src)
	default:
		if idx := strings.IndexByte(raw, '{'); idx > 0 {
			raw = raw[:idx]
		}
	}
	compact := strings.Join(strings.Fields(raw), " ")
	if len(compact) > 200 {
		compact = compact[:200]
	}
	if dec != "" && !strings.HasPrefix(compact, dec) {
		return dec + " " + compact
	}
	return compact
}

func trimRubySignature(raw string, n *tree_sitter.Node, src []byte) string {
	if n != nil {
		if params := n.ChildByFieldName("parameters"); params != nil &&
			params.EndByte() > n.StartByte() && params.EndByte() <= uint(len(src)) {
			return strings.TrimSpace(string(src[n.StartByte():params.EndByte()]))
		}
		if body := n.ChildByFieldName("body"); body != nil &&
			body.StartByte() > n.StartByte() && body.StartByte() <= uint(len(src)) {
			raw = string(src[n.StartByte():body.StartByte()])
		}
	}
	if idx := strings.IndexAny(raw, "\r\n;"); idx > 0 {
		raw = raw[:idx]
	}
	return strings.TrimSpace(raw)
}

func trimPythonSignature(raw string, n *tree_sitter.Node, src []byte) string {
	idxCRLF := strings.Index(raw, ":\r\n")
	idxLF := strings.Index(raw, ":\n")
	switch {
	case idxCRLF > 0 && (idxLF < 0 || idxCRLF < idxLF):
		return raw[:idxCRLF+1]
	case idxLF > 0:
		return raw[:idxLF+1]
	}
	if n != nil {
		if body := n.ChildByFieldName("body"); body != nil &&
			body.StartByte() > n.StartByte() && body.StartByte() <= uint(len(src)) {
			return string(src[n.StartByte():body.StartByte()])
		}
	}
	if idx := strings.LastIndexByte(raw, ':'); idx > 0 {
		return raw[:idx+1]
	}
	return raw
}

func (e *tsExtractor) addNode(n *tree_sitter.Node, name, kind, receiver string, exported, isTest bool, decorators string) string {
	return e.addNodeWithStart(n, n, name, kind, receiver, exported, isTest, decorators)
}

func (e *tsExtractor) addNodeWithStart(n, startNode *tree_sitter.Node, name, kind, receiver string, exported, isTest bool, decorators string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	uid := e.uids.next(e.out.Path, kind, receiver, name)
	if startNode == nil {
		startNode = n
	}
	startLine := tsStartLine(startNode)
	endLine := max(startLine, tsEndLine(n))
	e.out.Nodes = append(e.out.Nodes, extractedNode{
		UID:        uid,
		Path:       e.out.Path,
		Name:       name,
		Qualified:  qualifiedSymbolName(e.out.ModulePath, receiver, name),
		Kind:       kind,
		Language:   e.out.Language,
		Extractor:  ExtractorTreeSitter,
		Exported:   exported,
		IsTest:     e.isTest || isTest,
		StartLine:  startLine,
		EndLine:    endLine,
		Signature:  e.signature(n, decorators),
		Receiver:   receiver,
		ModulePath: e.out.ModulePath,
	})
	return uid
}

func (e *tsExtractor) addImport(importPath, qualifier string, line int) {
	importPath = strings.TrimSpace(strings.Trim(importPath, `"'<>`))
	if importPath == "" {
		return
	}
	if qualifier == "" {
		qualifier = defaultLexicalImportAlias(importPath)
	}
	e.out.RawRefs = append(e.out.RawRefs, extractedRawRef{
		SourceUID:  fileModuleUID(e.out.Path),
		SourcePath: e.out.Path,
		EdgeKind:   EdgeKindImports,
		TargetName: importPath,
		Qualifier:  qualifier,
		Line:       line,
	})
}

func (e *tsExtractor) addInherits(sourceUID, baseName string, line int) {
	if sourceUID == "" {
		return
	}
	for _, name := range splitBaseTypeNames(baseName) {
		e.out.RawRefs = append(e.out.RawRefs, extractedRawRef{
			SourceUID:  sourceUID,
			SourcePath: e.out.Path,
			EdgeKind:   EdgeKindInherits,
			TargetName: name,
			Line:       line,
		})
	}
}

func (e *tsExtractor) addCall(sourceUID, receiver, qualifier, target string, line int) {
	target = strings.TrimSpace(target)
	if sourceUID == "" || target == "" {
		return
	}
	qualifier = strings.TrimSpace(qualifier)
	if qualifier == "" && isCallKeyword(e.out.Language, target) {
		return
	}
	if (qualifier == "super" && e.out.Language != "rust") || (e.out.Language == "csharp" && qualifier == "base") {
		e.addSuperCall(sourceUID, receiver, qualifier, "", target, line)
		return
	}
	if qualifier == "this" || qualifier == "self" || qualifier == "Self" {
		qualifier = receiver
	}
	e.out.RawRefs = append(e.out.RawRefs, extractedRawRef{
		SourceUID:  sourceUID,
		SourcePath: e.out.Path,
		EdgeKind:   EdgeKindCalls,
		TargetName: target,
		Qualifier:  qualifier,
		Line:       line,
	})
}

func (e *tsExtractor) addSuperCall(sourceUID, receiver, origQual, baseHint, target string, line int) {
	target = strings.TrimSpace(target)
	if sourceUID == "" || target == "" {
		return
	}
	e.pendingSuperCalls = append(e.pendingSuperCalls, pendingSuperCall{
		sourceUID: sourceUID,
		receiver:  strings.TrimSpace(receiver),
		origQual:  strings.TrimSpace(origQual),
		baseHint:  strings.TrimSpace(baseHint),
		target:    target,
		line:      line,
	})
}

func (e *tsExtractor) addPendingCtorCall(sourceUID, namespaceQual, ctorName string, line int) {
	ctorName = strings.TrimSpace(ctorName)
	namespaceQual = strings.TrimSpace(namespaceQual)
	if sourceUID == "" || ctorName == "" {
		return
	}
	e.pendingCtorCalls = append(e.pendingCtorCalls, pendingCtorCall{
		sourceUID:     sourceUID,
		namespaceQual: namespaceQual,
		ctorName:      ctorName,
		line:          line,
	})
}

func (e *tsExtractor) finalizeRefs() {
	finalizeExtractedRefs(e.out, e.pendingSuperCalls, e.pendingCtorCalls)
	e.pendingSuperCalls = nil
	e.pendingCtorCalls = nil
}

func (e *tsExtractor) addReference(sourceUID, qualifier, target string, line int) {
	target = strings.TrimSpace(target)
	if sourceUID == "" || target == "" {
		return
	}
	e.out.RawRefs = append(e.out.RawRefs, extractedRawRef{
		SourceUID:  sourceUID,
		SourcePath: e.out.Path,
		EdgeKind:   EdgeKindReferences,
		TargetName: target,
		Qualifier:  strings.TrimSpace(qualifier),
		Line:       line,
	})
}

func tsFindFirstChildByKinds(n *tree_sitter.Node, kinds ...string) *tree_sitter.Node {
	if n == nil {
		return nil
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		if ch := n.Child(i); ch != nil && slices.Contains(kinds, ch.Kind()) {
			return ch
		}
	}
	return nil
}

func (e *tsExtractor) collectLeadingSiblingsText(n *tree_sitter.Node, kinds ...string) string {
	if n == nil {
		return ""
	}
	var parts []string
	for prev := n.PrevNamedSibling(); prev != nil && slices.Contains(kinds, prev.Kind()); prev = prev.PrevNamedSibling() {
		parts = append([]string{strings.TrimSpace(e.text(prev))}, parts...)
	}
	return strings.Join(parts, " ")
}

func (e *tsExtractor) collectChildKindsText(n *tree_sitter.Node, kinds ...string) string {
	if n == nil {
		return ""
	}
	var parts []string
	for i := uint(0); i < n.ChildCount(); i++ {
		if ch := n.Child(i); ch != nil && slices.Contains(kinds, ch.Kind()) {
			parts = append(parts, strings.TrimSpace(e.text(ch)))
		}
	}
	return strings.Join(parts, " ")
}
