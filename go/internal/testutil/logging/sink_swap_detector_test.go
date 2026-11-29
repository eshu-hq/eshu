// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package logging

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
)

// globalSinkSwaps names the package-level functions that repoint a
// process-global logger. A test that uses one directly shares the sink with
// every parallel test and leaked goroutine in its binary, and
// slog.SetDefault(previous) does not undo the standard-logger redirect a
// custom handler installed (#11754, #11774).
var globalSinkSwaps = map[string]map[string]bool{
	"log":      {"SetOutput": true, "SetFlags": true, "SetPrefix": true},
	"log/slog": {"SetDefault": true},
}

// defaultLoggerSetters names the methods that repoint the logger returned by
// log.Default or slog.Default.
var defaultLoggerSetters = map[string]bool{"SetOutput": true, "SetFlags": true, "SetPrefix": true}

type sinkSwap struct {
	line     int
	function string
	call     string
}

// sinkImports maps the names a file uses for log and log/slog to import paths.
type sinkImports struct {
	named map[string]string // import name -> import path
	dot   []string          // import paths brought in with a dot import
}

func newSinkImports(file *ast.File) sinkImports {
	imports := sinkImports{named: map[string]string{}}
	for _, imp := range file.Imports {
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil || globalSinkSwaps[importPath] == nil {
			continue
		}
		name := importPath[strings.LastIndex(importPath, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		switch name {
		case "_":
		case ".":
			imports.dot = append(imports.dot, importPath)
		default:
			imports.named[name] = importPath
		}
	}
	return imports
}

func (i sinkImports) empty() bool { return len(i.named) == 0 && len(i.dot) == 0 }

// setter returns the import path when expr names a package-level setter in
// globalSinkSwaps: `pkg.Setter` through any import name, or a bare `Setter`
// when the file dot-imports the package.
func (i sinkImports) setter(expr ast.Expr) (string, string, bool) {
	return i.member(expr, func(path, name string) bool { return globalSinkSwaps[path][name] })
}

// defaultLogger returns the import path when expr is `pkg.Default` (or a bare
// `Default` under a dot import) of log or log/slog.
func (i sinkImports) defaultLogger(expr ast.Expr) (string, bool) {
	path, _, ok := i.member(expr, func(_, name string) bool { return name == "Default" })
	return path, ok
}

func (i sinkImports) member(expr ast.Expr, match func(path, name string) bool) (string, string, bool) {
	switch e := expr.(type) {
	case *ast.SelectorExpr:
		pkg, ok := e.X.(*ast.Ident)
		if !ok {
			return "", "", false
		}
		path, ok := i.named[pkg.Name]
		if !ok || !match(path, e.Sel.Name) {
			return "", "", false
		}
		return path, e.Sel.Name, true
	case *ast.Ident:
		for _, path := range i.dot {
			if match(path, e.Name) {
				return path, e.Name, true
			}
		}
	}
	return "", "", false
}

// findGlobalSinkSwaps parses path and returns every spelling that repoints a
// process-global logger, each node counted once, resolved through the file's
// import names:
//
//   - a call: log.SetOutput(w), log.SetFlags(n), log.SetPrefix(p),
//     slog.SetDefault(l), including aliased imports and dot imports;
//   - a function value of one of those: f := log.SetOutput, a package-level
//     var, an argument, or a field assignment;
//   - a setter chained off the default logger: log.Default().SetOutput(w),
//     .SetFlags, or .SetPrefix, including through slog.Default.
//
// It does not follow a logger held in a variable (l := log.Default();
// l.SetOutput(w)); that needs type information.
func findGlobalSinkSwaps(path string) ([]sinkSwap, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(src, []byte("SetOutput")) && !bytes.Contains(src, []byte("SetFlags")) &&
		!bytes.Contains(src, []byte("SetPrefix")) && !bytes.Contains(src, []byte("SetDefault")) {
		return nil, nil
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	imports := newSinkImports(file)
	if imports.empty() {
		return nil, nil
	}

	var found []sinkSwap
	for _, decl := range file.Decls {
		function := "<package>"
		if fn, ok := decl.(*ast.FuncDecl); ok {
			function = fn.Name.Name
		}
		declared := declaredIdents(decl)
		record := func(pos token.Pos, call string) {
			found = append(found, sinkSwap{line: fset.Position(pos).Line, function: function, call: call})
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if importPath, name, ok := imports.setter(n); ok {
					record(n.Pos(), importPath+"."+name)
					return true
				}
				if !defaultLoggerSetters[n.Sel.Name] {
					return true
				}
				if call, ok := n.X.(*ast.CallExpr); ok {
					if importPath, ok := imports.defaultLogger(call.Fun); ok {
						record(n.Pos(), importPath+".Default()."+n.Sel.Name)
					}
				}
			case *ast.Ident:
				if declared[n] {
					return true
				}
				if importPath, name, ok := imports.setter(n); ok {
					record(n.Pos(), importPath+"."+name)
				}
			}
			return true
		})
	}
	return found, nil
}

// declaredIdents returns the identifiers under node that name or label
// something rather than refer to a dot-imported function: selector members,
// declared names, struct fields, and composite-literal keys.
func declaredIdents(node ast.Node) map[*ast.Ident]bool {
	declared := map[*ast.Ident]bool{}
	ast.Inspect(node, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			declared[n.Sel] = true
		case *ast.FuncDecl:
			declared[n.Name] = true
		case *ast.TypeSpec:
			declared[n.Name] = true
		case *ast.Field:
			for _, name := range n.Names {
				declared[name] = true
			}
		case *ast.ValueSpec:
			for _, name := range n.Names {
				declared[name] = true
			}
		case *ast.KeyValueExpr:
			if key, ok := n.Key.(*ast.Ident); ok {
				declared[key] = true
			}
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				for _, lhs := range n.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						declared[id] = true
					}
				}
			}
		}
		return true
	})
	return declared
}
