// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package linksfreshnessstore_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// advisoryCall matches the start of any advisory-lock function call.
var advisoryCall = regexp.MustCompile(`pg_(?:try_)?advisory(?:_xact)?_lock(?:_shared)?\s*\(`)

// lockClass is the class (first key) of one two-integer advisory lock site in
// the tree, resolved to what PostgreSQL will compute: an integer, or a string
// the site passes to hashtext().
type lockClass struct {
	site     string
	integer  *int64
	hashtext *string
}

// lockSite is one two-integer advisory call found in a SQL text: its first
// argument, and the Go context needed to resolve a bind parameter.
type lockSite struct {
	pos      string
	firstArg string
	constRef string        // name of the Go const holding the SQL, if any
	literal  *ast.BasicLit // the Go string literal holding the SQL
	file     *ast.File     // the Go file holding literal, if any
	dir      string
}

type resolvedBind struct {
	lit  *ast.BasicLit
	from string
}

// callArgs returns the top-level arguments of the call whose "(" is at open.
func callArgs(text string, open int) ([]string, bool) {
	depth, start, inQuote := 0, open+1, false
	var args []string
	for i := open; i < len(text); i++ {
		switch c := text[i]; {
		case c == '\'':
			inQuote = !inQuote
		case inQuote:
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return append(args, strings.TrimSpace(text[start:i])), true
			}
		case c == ',' && depth == 1:
			args = append(args, strings.TrimSpace(text[start:i]))
			start = i + 1
		}
	}
	return nil, false
}

// twoIntegerSites lists the two-argument advisory calls in one SQL text.
func twoIntegerSites(text string) []string {
	var firsts []string
	for _, loc := range advisoryCall.FindAllStringIndex(text, -1) {
		if args, ok := callArgs(text, loc[1]-1); ok && len(args) == 2 {
			firsts = append(firsts, args[0])
		}
	}
	return firsts
}

var (
	intLiteral   = regexp.MustCompile(`^-?\d+$`)
	hashLiteral  = regexp.MustCompile(`^hashtext\(\s*'((?:[^']|'')*)'\s*\)$`)
	bindParam    = regexp.MustCompile(`^(?:hashtext\(\s*)?\$(\d+)(?:::\w+)?\s*\)?$`)
	stripSQLNote = regexp.MustCompile(`(?m)--.*$`)
)

type exportedConst struct {
	lit     *ast.BasicLit
	dir     string
	pkgName string
}

type advisoryScanner struct {
	fset         *token.FileSet
	consts       map[string]map[string]*ast.BasicLit
	constsByName map[string][]exportedConst
	dirGoPaths   map[string][]string
	parsedPath   map[string]bool
	dirFiles     map[string][]*ast.File
	files        []*ast.File
	fileDirs     []string
	sites        []lockSite
}

func newAdvisoryScanner() *advisoryScanner {
	return &advisoryScanner{
		fset:         token.NewFileSet(),
		consts:       map[string]map[string]*ast.BasicLit{},
		constsByName: map[string][]exportedConst{},
		dirGoPaths:   map[string][]string{},
		parsedPath:   map[string]bool{},
		dirFiles:     map[string][]*ast.File{},
	}
}

func (s *advisoryScanner) parseGoFile(path, dir string, raw []byte) (*ast.File, error) {
	if s.parsedPath[path] {
		return nil, nil
	}
	file, err := parser.ParseFile(s.fset, path, raw, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	s.parsedPath[path] = true
	s.files = append(s.files, file)
	s.fileDirs = append(s.fileDirs, dir)
	s.dirFiles[dir] = append(s.dirFiles[dir], file)
	for _, rawDecl := range file.Decls {
		decl, ok := rawDecl.(*ast.GenDecl)
		if !ok || decl.Tok != token.CONST {
			continue
		}
		for _, rawSpec := range decl.Specs {
			spec, ok := rawSpec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range spec.Names {
				if i < len(spec.Values) {
					if lit, ok := spec.Values[i].(*ast.BasicLit); ok {
						if s.consts[dir] == nil {
							s.consts[dir] = map[string]*ast.BasicLit{}
						}
						s.consts[dir][name.Name] = lit
						if ast.IsExported(name.Name) {
							s.constsByName[name.Name] = append(s.constsByName[name.Name], exportedConst{
								lit:     lit,
								dir:     dir,
								pkgName: file.Name.Name,
							})
						}
					}
				}
			}
		}
	}
	return file, nil
}

func (s *advisoryScanner) ensureDirParsed(dir string) error {
	for _, path := range s.dirGoPaths[dir] {
		if s.parsedPath[path] {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if _, err := s.parseGoFile(path, dir, raw); err != nil {
			return err
		}
	}
	return nil
}

func fileHasImportIdent(file *ast.File, identName, constDir, constPkgName string) bool {
	if file == nil {
		return false
	}
	dirBase := filepath.Base(constDir)
	for _, imp := range file.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				continue
			}
			if imp.Name.Name == identName &&
				(impPath == dirBase || strings.HasSuffix(impPath, "/"+dirBase) || path.Base(impPath) == constPkgName) {
				return true
			}
			continue
		}
		if identName == constPkgName &&
			(path.Base(impPath) == identName || impPath == dirBase || strings.HasSuffix(impPath, "/"+dirBase)) {
			return true
		}
	}
	return false
}

func (s *advisoryScanner) resolveConstArg(
	expr ast.Expr, file *ast.File, dir string,
	enclosingFn *ast.FuncDecl, enclosingLits []*ast.FuncLit,
) (*ast.BasicLit, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return e, true
	case *ast.Ident:
		lit, ok := s.consts[dir][e.Name]
		return lit, ok
	case *ast.SelectorExpr:
		if !ast.IsExported(e.Sel.Name) {
			return nil, false
		}
		pkgIdent, ok := e.X.(*ast.Ident)
		if !ok || identLocallyBound(enclosingFn, enclosingLits, pkgIdent.Name) {
			return nil, false
		}
		var matched []*ast.BasicLit
		for _, ec := range s.constsByName[e.Sel.Name] {
			if fileHasImportIdent(file, pkgIdent.Name, ec.dir, ec.pkgName) {
				matched = append(matched, ec.lit)
			}
		}
		if len(matched) == 1 {
			return matched[0], true
		}
	}
	return nil, false
}

func inspectWithScope(file *ast.File, fn func(node, parent ast.Node, enclosingFn *ast.FuncDecl, enclosingLits []*ast.FuncLit) bool) {
	var enclosingFn *ast.FuncDecl
	var enclosingLits []*ast.FuncLit
	var stack []ast.Node
	pop := func() {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch top.(type) {
		case *ast.FuncDecl:
			enclosingFn = nil
		case *ast.FuncLit:
			enclosingLits = enclosingLits[:len(enclosingLits)-1]
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			pop()
			return false
		}
		var parent ast.Node
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		stack = append(stack, n)
		switch node := n.(type) {
		case *ast.FuncDecl:
			enclosingFn = node
		case *ast.FuncLit:
			enclosingLits = append(enclosingLits, node)
		}
		if !fn(n, parent, enclosingFn, enclosingLits) {
			pop()
			return false
		}
		return true
	})
}

func paramInfo(params *ast.FieldList, name string) (idx int, found, variadic bool) {
	if params == nil {
		return -1, false, false
	}
	pos := 0
	for _, field := range params.List {
		_, isEllipsis := field.Type.(*ast.Ellipsis)
		if len(field.Names) == 0 {
			pos++
			continue
		}
		for _, paramName := range field.Names {
			if paramName.Name == name {
				return pos, true, isEllipsis
			}
			pos++
		}
	}
	return -1, false, false
}

func identShadowedOrMutated(fn *ast.FuncDecl, enclosingLits []*ast.FuncLit, name string) bool {
	for _, lit := range enclosingLits {
		if _, found, _ := paramInfo(lit.Type.Params, name); found {
			return true
		}
		if _, found, _ := paramInfo(lit.Type.Results, name); found {
			return true
		}
	}
	var bodies []*ast.BlockStmt
	if fn != nil && fn.Body != nil {
		bodies = append(bodies, fn.Body)
	} else {
		for _, lit := range enclosingLits {
			if lit.Body != nil {
				bodies = append(bodies, lit.Body)
			}
		}
	}
	if len(bodies) == 0 {
		return false
	}
	mutated := false
	isName := func(e ast.Expr) bool {
		id, ok := e.(*ast.Ident)
		return ok && id.Name == name
	}
	for _, body := range bodies {
		if mutated {
			break
		}
		ast.Inspect(body, func(n ast.Node) bool {
			if mutated {
				return false
			}
			switch stmt := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range stmt.Lhs {
					if isName(lhs) {
						mutated = true
						return false
					}
				}
			case *ast.IncDecStmt:
				mutated = isName(stmt.X)
			case *ast.ValueSpec:
				for _, id := range stmt.Names {
					if id.Name == name {
						mutated = true
						return false
					}
				}
			case *ast.RangeStmt:
				mutated = isName(stmt.Key) || isName(stmt.Value)
			case *ast.UnaryExpr:
				mutated = stmt.Op == token.AND && isName(stmt.X)
			}
			return !mutated
		})
	}
	return mutated
}

func identLocallyBound(fn *ast.FuncDecl, enclosingLits []*ast.FuncLit, name string) bool {
	if fn != nil {
		if _, found, _ := paramInfo(fn.Recv, name); found {
			return true
		}
		if _, found, _ := paramInfo(fn.Type.Params, name); found {
			return true
		}
		if _, found, _ := paramInfo(fn.Type.Results, name); found {
			return true
		}
	}
	return identShadowedOrMutated(fn, enclosingLits, name)
}

func isNonValueIdentPosition(id *ast.Ident, parent ast.Node) bool {
	switch p := parent.(type) {
	case *ast.FuncDecl:
		return p.Name == id
	case *ast.SelectorExpr:
		return p.Sel == id
	case *ast.KeyValueExpr:
		return p.Key == id
	case *ast.Field, *ast.LabeledStmt, *ast.BranchStmt, *ast.ImportSpec:
		return true
	case *ast.TypeSpec:
		return p.Name == id
	case *ast.CallExpr:
		return p.Fun == id
	}
	return false
}

func (s *advisoryScanner) resolveExpr(
	expr ast.Expr, file *ast.File, dir, pkgName string,
	enclosingFn *ast.FuncDecl, enclosingLits []*ast.FuncLit,
	visited map[string]bool,
) ([]resolvedBind, []string) {
	if ident, ok := expr.(*ast.Ident); ok {
		if enclosingFn != nil {
			if idx, isParam, isVariadic := paramInfo(enclosingFn.Type.Params, ident.Name); isParam {
				switch {
				case isVariadic:
					return nil, []string{fmt.Sprintf("variadic parameter %s of %s", ident.Name, enclosingFn.Name.Name)}
				case enclosingFn.Recv != nil:
					return nil, []string{fmt.Sprintf("method parameter %s of %s", ident.Name, enclosingFn.Name.Name)}
				case ast.IsExported(enclosingFn.Name.Name):
					return nil, []string{fmt.Sprintf("exported function parameter %s of %s", ident.Name, enclosingFn.Name.Name)}
				case identShadowedOrMutated(enclosingFn, enclosingLits, ident.Name):
					return nil, []string{fmt.Sprintf("shadowed or reassigned parameter %s of %s", ident.Name, enclosingFn.Name.Name)}
				default:
					return s.resolveHelperParam(dir, pkgName, enclosingFn.Name.Name, idx, visited)
				}
			}
		}
		if identLocallyBound(enclosingFn, enclosingLits, ident.Name) {
			return nil, []string{fmt.Sprintf("locally bound identifier %s", ident.Name)}
		}
	}
	if sel, ok := expr.(*ast.SelectorExpr); ok {
		if pkgIdent, ok := sel.X.(*ast.Ident); ok && identLocallyBound(enclosingFn, enclosingLits, pkgIdent.Name) {
			return nil, []string{fmt.Sprintf("locally bound selector base %s", pkgIdent.Name)}
		}
	}
	if lit, ok := s.resolveConstArg(expr, file, dir, enclosingFn, enclosingLits); ok {
		return []resolvedBind{{lit: lit}}, nil
	}
	return nil, []string{"no resolvable call argument"}
}

func (s *advisoryScanner) resolveHelperParam(
	dir, pkgName, helperName string, paramIdx int, visited map[string]bool,
) ([]resolvedBind, []string) {
	visitKey := fmt.Sprintf("%s\x00%s\x00%d", dir, helperName, paramIdx)
	if visited[visitKey] {
		return nil, []string{fmt.Sprintf("recursive helper call cycle via %s", helperName)}
	}
	visited[visitKey] = true
	defer delete(visited, visitKey)

	if err := s.ensureDirParsed(dir); err != nil {
		return nil, []string{fmt.Sprintf("parse package %s: %v", dir, err)}
	}

	var resolved []resolvedBind
	var unresolved []string
	callCount := 0
	for _, file := range s.dirFiles[dir] {
		if file.Name.Name != pkgName {
			continue
		}
		inspectWithScope(file, func(node, parent ast.Node, enclosingFn *ast.FuncDecl, enclosingLits []*ast.FuncLit) bool {
			switch n := node.(type) {
			case *ast.CallExpr:
				id, ok := n.Fun.(*ast.Ident)
				if !ok || id.Name != helperName {
					return true
				}
				if identLocallyBound(enclosingFn, enclosingLits, helperName) {
					unresolved = append(unresolved, fmt.Sprintf("%s: helper %s shadowed locally", s.fset.Position(n.Pos()), helperName))
					return true
				}
				callCount++
				callerPos := s.fset.Position(n.Pos()).String()
				if paramIdx >= len(n.Args) || (n.Ellipsis.IsValid() && paramIdx >= len(n.Args)-1) {
					unresolved = append(unresolved, fmt.Sprintf("caller %s of %s missing positional arg %d", callerPos, helperName, paramIdx))
					return true
				}
				binds, reasons := s.resolveExpr(n.Args[paramIdx], file, dir, pkgName, enclosingFn, enclosingLits, visited)
				for _, b := range binds {
					from := callerPos
					if b.from != "" {
						from = callerPos + " <- " + b.from
					}
					resolved = append(resolved, resolvedBind{lit: b.lit, from: from})
				}
				for _, reason := range reasons {
					unresolved = append(unresolved, fmt.Sprintf("caller %s of %s: %s", callerPos, helperName, reason))
				}
			case *ast.Ident:
				if n.Name != helperName || isNonValueIdentPosition(n, parent) {
					return true
				}
				if identLocallyBound(enclosingFn, enclosingLits, helperName) {
					unresolved = append(unresolved, fmt.Sprintf("%s: helper %s shadowed locally", s.fset.Position(n.Pos()), helperName))
					return true
				}
				unresolved = append(unresolved, fmt.Sprintf("%s: helper %s referenced as a function value", s.fset.Position(n.Pos()), helperName))
			}
			return true
		})
	}
	if callCount == 0 && len(unresolved) == 0 {
		unresolved = append(unresolved, fmt.Sprintf("helper %s has zero callers in package %s", helperName, pkgName))
	}
	return resolved, unresolved
}

func (s *advisoryScanner) bindArgs(site lockSite, n int) ([]resolvedBind, []string) {
	var searchFiles []*ast.File
	var searchDirs []string
	switch {
	case site.constRef == "" && site.file != nil:
		searchFiles = []*ast.File{site.file}
		searchDirs = []string{site.dir}
	case site.constRef != "" && !ast.IsExported(site.constRef):
		if err := s.ensureDirParsed(site.dir); err != nil {
			return nil, []string{fmt.Sprintf("parse package %s: %v", site.dir, err)}
		}
		searchFiles = s.dirFiles[site.dir]
		searchDirs = make([]string, len(searchFiles))
		for i := range searchDirs {
			searchDirs[i] = site.dir
		}
	default:
		if err := s.ensureDirParsed(site.dir); err != nil {
			return nil, []string{fmt.Sprintf("parse package %s: %v", site.dir, err)}
		}
		searchFiles = s.files
		searchDirs = s.fileDirs
	}

	var resolved []resolvedBind
	var unresolved []string
	matchedCalls := 0
	for i, file := range searchFiles {
		dir := searchDirs[i]
		inspectWithScope(file, func(node, _ ast.Node, enclosingFn *ast.FuncDecl, enclosingLits []*ast.FuncLit) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			for a, arg := range call.Args {
				match := false
				switch v := arg.(type) {
				case *ast.BasicLit:
					match = v == site.literal
				case *ast.Ident:
					match = site.constRef != "" && dir == site.dir && v.Name == site.constRef
				case *ast.SelectorExpr:
					match = site.constRef != "" && ast.IsExported(site.constRef) && v.Sel.Name == site.constRef
				}
				if !match {
					continue
				}
				matchedCalls++
				if a+n >= len(call.Args) || (call.Ellipsis.IsValid() && a+n >= len(call.Args)-1) {
					unresolved = append(unresolved, fmt.Sprintf("call at %s has only %d bind args for $%d", s.fset.Position(call.Pos()), len(call.Args)-a-1, n))
					continue
				}
				binds, reasons := s.resolveExpr(call.Args[a+n], file, dir, file.Name.Name, enclosingFn, enclosingLits, map[string]bool{})
				resolved = append(resolved, binds...)
				unresolved = append(unresolved, reasons...)
			}
			return true
		})
	}
	if matchedCalls == 0 {
		return nil, []string{"no resolvable call argument"}
	}
	return resolved, unresolved
}

// scanAdvisoryClasses resolves every two-integer advisory lock class under
// root, skipping the directory skipDir (the package under test). A site whose
// class cannot be resolved is returned as unresolved: the caller fails on it,
// so a new lock shape cannot slip past the check silently.
func scanAdvisoryClasses(t *testing.T, root, skipDir string) (classes []lockClass, unresolved []string) {
	t.Helper()
	scanner := newAdvisoryScanner()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == skipDir || d.Name() == "vendor" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		dir := filepath.Dir(path)
		switch {
		case strings.HasSuffix(path, ".sql"):
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, first := range twoIntegerSites(stripSQLNote.ReplaceAllString(string(raw), "")) {
				scanner.sites = append(scanner.sites, lockSite{pos: path, firstArg: first, dir: dir})
			}
		case strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go"):
			scanner.dirGoPaths[dir] = append(scanner.dirGoPaths[dir], path)
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !strings.Contains(string(raw), "advisory") && !strings.Contains(string(raw), "const") {
				return nil
			}
			file, err := scanner.parseGoFile(path, dir, raw)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				text, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				for _, first := range twoIntegerSites(text) {
					scanner.sites = append(scanner.sites, lockSite{
						pos: scanner.fset.Position(lit.Pos()).String(), firstArg: first,
						literal: lit, file: file, dir: dir,
					})
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
	for _, file := range scanner.files {
		for _, rawDecl := range file.Decls {
			decl, ok := rawDecl.(*ast.GenDecl)
			if !ok || decl.Tok != token.CONST {
				continue
			}
			for _, rawSpec := range decl.Specs {
				spec, ok := rawSpec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for j, value := range spec.Values {
					for k := range scanner.sites {
						if scanner.sites[k].literal != nil && scanner.sites[k].literal == value && j < len(spec.Names) {
							scanner.sites[k].constRef = spec.Names[j].Name
						}
					}
				}
			}
		}
	}
	for _, site := range scanner.sites {
		switch first := site.firstArg; {
		case intLiteral.MatchString(first):
			v, _ := strconv.ParseInt(first, 10, 64)
			classes = append(classes, lockClass{site: site.pos, integer: &v})
		case hashLiteral.MatchString(first):
			s := strings.ReplaceAll(hashLiteral.FindStringSubmatch(first)[1], "''", "'")
			classes = append(classes, lockClass{site: site.pos, hashtext: &s})
		case bindParam.MatchString(first) && site.literal != nil:
			n, _ := strconv.Atoi(bindParam.FindStringSubmatch(first)[1])
			binds, reasons := scanner.bindArgs(site, n)
			for _, reason := range reasons {
				unresolved = append(unresolved, fmt.Sprintf("%s: %s (%s)", site.pos, first, reason))
			}
			if len(binds) == 0 && len(reasons) == 0 {
				unresolved = append(unresolved, fmt.Sprintf("%s: %s (no resolvable call argument)", site.pos, first))
				continue
			}
			for _, b := range binds {
				siteLabel := site.pos
				if b.from != "" {
					siteLabel = fmt.Sprintf("%s (caller %s)", site.pos, b.from)
				}
				c, reason := bindToLockClass(siteLabel, first, b.lit)
				if reason != "" {
					unresolved = append(unresolved, reason)
					continue
				}
				classes = append(classes, c)
			}
		default:
			unresolved = append(unresolved, fmt.Sprintf("%s: class expression %q", site.pos, first))
		}
	}
	return classes, unresolved
}

func bindToLockClass(siteLabel, first string, lit *ast.BasicLit) (lockClass, string) {
	c := lockClass{site: siteLabel}
	switch lit.Kind {
	case token.INT:
		v, err := strconv.ParseInt(lit.Value, 0, 64)
		if err != nil {
			return c, fmt.Sprintf("%s: %s bound to unparsable int %s", siteLabel, first, lit.Value)
		}
		c.integer = &v
	case token.STRING:
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			return c, fmt.Sprintf("%s: %s bound to unparsable string %s", siteLabel, first, lit.Value)
		}
		if !strings.HasPrefix(first, "hashtext") {
			return c, fmt.Sprintf("%s: %s bound to a string without hashtext", siteLabel, first)
		}
		c.hashtext = &s
	default:
		return c, fmt.Sprintf("%s: %s bound to %s", siteLabel, first, lit.Value)
	}
	return c, ""
}

// collisions evaluates every class in PostgreSQL and lists those equal to want.
func (l *ledgerDB) collisions(t *testing.T, classes []lockClass, want int64) []string {
	t.Helper()
	var hits []string
	for _, c := range classes {
		var v int64
		if c.integer != nil {
			v = *c.integer
		} else if err := l.raw.QueryRowContext(l.ctx, `SELECT hashtext($1)`, *c.hashtext).Scan(&v); err != nil {
			t.Fatalf("hashtext: %v", err)
		}
		if v == want {
			hits = append(hits, c.site)
		}
	}
	return hits
}

func goModuleRoot(t *testing.T) (root, self string) {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	self = filepath.Dir(file)
	return filepath.Clean(filepath.Join(self, "..", "..", "..", "..", "..")), self
}

func ptrInt64(v int64) *int64 { return &v }
