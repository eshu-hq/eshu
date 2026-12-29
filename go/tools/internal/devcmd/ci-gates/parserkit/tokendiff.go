// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const (
	internalImportPrefix = "github.com/eshu-hq/eshu/go/internal/"
	repoModulePrefix     = "github.com/eshu-hq/eshu/"
)

type sourceToken struct {
	kind token.Token
	lit  string
}

type importRename struct {
	oldPath, newPath string
	oldName, newName string
}

type sourceParts struct {
	prefix, imports, suffix []byte
	specs                   []string
}

func isCommentOnlyOrMoveDiff(repoRoot, base, file string) bool {
	if base == "" || isDeadCodeMaturitySource(file) {
		return false
	}
	mergeBase := base
	if out, err := gitOutput(repoRoot, "merge-base", base, "HEAD"); err == nil {
		if mb := strings.TrimSpace(string(out)); mb != "" {
			mergeBase = mb
		}
	}

	baseSrc, err := gitOutput(repoRoot, "show", mergeBase+":"+file)
	if err != nil {
		return false
	}
	headSrc, err := gitOutput(repoRoot, "show", "HEAD:"+file)
	if err != nil {
		return false
	}

	exempt, rename := classifySourceDiff(baseSrc, headSrc)
	if !exempt {
		return false
	}
	if rename == nil {
		return true
	}
	return isInternalPackageMove(repoRoot, mergeBase, rename.oldPath, rename.newPath)
}

func classifySourceDiff(baseSrc, headSrc []byte) (exempt bool, rename *importRename) {
	baseCgo, err := hasCgoImport(baseSrc)
	if err != nil {
		return false, nil
	}
	headCgo, err := hasCgoImport(headSrc)
	if err != nil {
		return false, nil
	}
	if baseCgo || headCgo {
		return false, nil
	}

	baseToks, err := tokenizeGoSource(baseSrc)
	if err != nil {
		return false, nil
	}
	headToks, err := tokenizeGoSource(headSrc)
	if err != nil {
		return false, nil
	}
	if sourceTokensEqual(baseToks, headToks) {
		return true, nil
	}

	r, ok, err := internalImportRenameOnly(baseSrc, headSrc)
	if err != nil || !ok {
		return false, nil
	}
	return true, &r
}

func hasCgoImport(src []byte) (bool, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "src.go", src, parser.ImportsOnly)
	if err != nil {
		return false, err
	}
	for _, imp := range f.Imports {
		if imp.Path.Value == `"C"` {
			return true, nil
		}
	}
	return false, nil
}

func tokenizeGoSource(src []byte) ([]sourceToken, error) {
	fset := token.NewFileSet()
	file := fset.AddFile("src.go", fset.Base(), len(src))
	var errs []string
	var s scanner.Scanner
	s.Init(file, src, func(pos token.Position, msg string) {
		errs = append(errs, fmt.Sprintf("%s: %s", pos, msg))
	}, scanner.ScanComments)

	var out []sourceToken
	for {
		_, kind, lit := s.Scan()
		if kind == token.EOF {
			break
		}
		if kind == token.COMMENT && isDroppableComment(lit) {
			continue
		}
		out = append(out, sourceToken{kind: kind, lit: lit})
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return out, nil
}

func isDroppableComment(lit string) bool {
	if !strings.HasPrefix(lit, "//") {
		return false
	}
	body := lit[len("//"):]
	switch {
	case strings.HasPrefix(body, "go:"):
		return false
	case body == "line" || strings.HasPrefix(body, "line "):
		return false
	case strings.HasPrefix(body, " +build"):
		return false
	default:
		return true
	}
}

func sourceTokensEqual(a, b []sourceToken) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].kind != b[i].kind {
			return false
		}
		if a[i].kind == token.SEMICOLON {
			continue
		}
		if a[i].lit != b[i].lit {
			return false
		}
	}
	return true
}

func splitGoImports(src []byte) (sourceParts, bool, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "src.go", src, parser.ImportsOnly)
	if err != nil {
		return sourceParts{}, false, err
	}
	if len(f.Decls) == 0 || len(f.Imports) == 0 {
		return sourceParts{}, false, nil
	}
	start := fset.Position(f.Decls[0].Pos()).Offset
	end := fset.Position(f.Decls[len(f.Decls)-1].End()).Offset
	var parts sourceParts
	for _, imp := range f.Imports {
		p, unquoteErr := strconv.Unquote(imp.Path.Value)
		if unquoteErr != nil {
			return sourceParts{}, false, unquoteErr
		}
		name := ""
		if imp.Name != nil {
			name = imp.Name.Name
		}
		parts.specs = append(parts.specs, name+"\x00"+p)
	}
	parts.prefix, parts.imports, parts.suffix = src[:start], src[start:end], src[end:]
	return parts, true, nil
}

func internalImportRenameOnly(baseSrc, headSrc []byte) (importRename, bool, error) {
	base, baseOK, err := splitGoImports(baseSrc)
	if err != nil || !baseOK {
		return importRename{}, false, err
	}
	head, headOK, err := splitGoImports(headSrc)
	if err != nil || !headOK {
		return importRename{}, false, err
	}

	removed := specDifference(base.specs, head.specs)
	added := specDifference(head.specs, base.specs)
	if len(removed) != 1 || len(added) != 1 {
		return importRename{}, false, nil
	}
	oldAlias, oldPath, _ := strings.Cut(removed[0], "\x00")
	newAlias, newPath, _ := strings.Cut(added[0], "\x00")
	if oldAlias != "" || newAlias != "" {
		return importRename{}, false, nil
	}
	if !strings.HasPrefix(oldPath, internalImportPrefix) || !strings.HasPrefix(newPath, internalImportPrefix) {
		return importRename{}, false, nil
	}
	r := importRename{
		oldPath: oldPath,
		newPath: newPath,
		oldName: path.Base(oldPath),
		newName: path.Base(newPath),
	}
	if !token.IsIdentifier(r.oldName) || !token.IsIdentifier(r.newName) {
		return importRename{}, false, nil
	}

	for _, region := range [][]byte{base.imports, head.imports} {
		ok, tokErr := plainImportTokens(region)
		if tokErr != nil || !ok {
			return importRename{}, false, tokErr
		}
	}
	if ok, eqErr := regionsEqual(base.prefix, head.prefix, nil); eqErr != nil || !ok {
		return importRename{}, false, eqErr
	}
	if ok, eqErr := regionsEqual(base.suffix, head.suffix, &r); eqErr != nil || !ok {
		return importRename{}, false, eqErr
	}
	return r, true, nil
}

func specDifference(a, b []string) []string {
	remaining := slices.Clone(b)
	var out []string
	for _, s := range a {
		if i := slices.Index(remaining, s); i >= 0 {
			remaining = slices.Delete(remaining, i, i+1)
			continue
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func plainImportTokens(region []byte) (bool, error) {
	toks, err := tokenizeGoSource(region)
	if err != nil {
		return false, err
	}
	for _, t := range toks {
		switch t.kind {
		case token.IMPORT, token.LPAREN, token.RPAREN, token.SEMICOLON, token.STRING, token.IDENT, token.PERIOD:
		default:
			return false, nil
		}
	}
	return true, nil
}

func regionsEqual(base, head []byte, rename *importRename) (bool, error) {
	baseToks, err := tokenizeGoSource(base)
	if err != nil {
		return false, err
	}
	headToks, err := tokenizeGoSource(head)
	if err != nil {
		return false, err
	}
	if rename != nil && rename.oldName != rename.newName {
		for i, t := range baseToks {
			if t.kind != token.IDENT {
				continue
			}
			if t.lit == rename.newName {
				return false, nil
			}
			if t.lit != rename.oldName {
				continue
			}
			qualifier := i+1 < len(baseToks) && baseToks[i+1].kind == token.PERIOD &&
				(i == 0 || baseToks[i-1].kind != token.PERIOD)
			if !qualifier {
				return false, nil
			}
			baseToks[i].lit = rename.newName
		}
	}
	return sourceTokensEqual(baseToks, headToks), nil
}

func goPackageDirHasFiles(repoRoot, ref, dir string) bool {
	out, err := gitOutput(repoRoot, "ls-tree", "--name-only", ref, "--", dir+"/")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasSuffix(strings.TrimRight(line, "\r"), ".go") {
			return true
		}
	}
	return false
}

func isInternalPackageMove(repoRoot, mergeBase, oldImport, newImport string) bool {
	if !strings.HasPrefix(oldImport, internalImportPrefix) || !strings.HasPrefix(newImport, internalImportPrefix) {
		return false
	}
	oldDir := strings.TrimPrefix(oldImport, repoModulePrefix)
	newDir := strings.TrimPrefix(newImport, repoModulePrefix)

	if !goPackageDirHasFiles(repoRoot, mergeBase, oldDir) ||
		goPackageDirHasFiles(repoRoot, "HEAD", oldDir) ||
		goPackageDirHasFiles(repoRoot, mergeBase, newDir) ||
		!goPackageDirHasFiles(repoRoot, "HEAD", newDir) {
		return false
	}

	oldHashes, ok := goPackageContentHashes(repoRoot, mergeBase, oldDir, path.Base(oldDir))
	if !ok || len(oldHashes) == 0 {
		return false
	}
	newHashes, ok := goPackageContentHashes(repoRoot, "HEAD", newDir, path.Base(newDir))
	if !ok || len(newHashes) == 0 {
		return false
	}
	return slices.Equal(oldHashes, newHashes)
}

func isASCIIIdent(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func goPackageContentHashes(repoRoot, ref, dir, name string) ([]string, bool) {
	if !isASCIIIdent(name) {
		return nil, false
	}
	out, err := gitOutput(repoRoot, "ls-tree", "-r", ref, "--", dir+"/")
	if err != nil {
		return nil, false
	}
	var hashes []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		meta, filePath, found := strings.Cut(line, "\t")
		if !found {
			return nil, false
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 || fields[1] != "blob" {
			continue
		}
		oid := fields[2]
		if strings.HasSuffix(filePath, ".md") {
			continue
		}
		rel := strings.TrimPrefix(filePath, dir+"/")
		isDirectGo := strings.HasSuffix(filePath, ".go") && !strings.Contains(rel, "/")
		if isDirectGo {
			raw, showErr := gitOutput(repoRoot, "show", ref+":"+filePath)
			if showErr != nil {
				return nil, false
			}
			norm := normalizePackageFile(string(raw), name)
			sum := sha256.Sum256([]byte(norm))
			hashes = append(hashes, "go:"+hex.EncodeToString(sum[:]))
		} else {
			hashes = append(hashes, "blob:"+oid)
		}
	}
	sort.Strings(hashes)
	return hashes, true
}

// normalizePackageFile replaces only the first package clause and first
// `// Package <name>` godoc lead with fixed placeholders, matching the awk
// normalization in the original shell verifier.
func normalizePackageFile(src, name string) string {
	pkgClause := "package " + name
	pkgTestClause := "package " + name + "_test"
	leadPrefix := "// Package " + name

	lines := strings.Split(src, "\n")
	clauseDone := false
	leadDone := false
	for i, line := range lines {
		if !clauseDone && (line == pkgClause || line == pkgTestClause) {
			line = strings.Replace(line, pkgClause, "package @PKG@", 1)
			clauseDone = true
		}
		if !leadDone && strings.HasPrefix(line, leadPrefix) &&
			(len(line) == len(leadPrefix) || line[len(leadPrefix)] == ' ') {
			line = "// Package @PKG@" + line[len(leadPrefix):]
			leadDone = true
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}
