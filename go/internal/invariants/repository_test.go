// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// goPackage holds the imports of one package directory: production, same
// package tests, and external (_test) test packages. Each map goes from an
// import name to the first file:line that imports it.
type goPackage struct {
	prod, test, xtest map[string]string
	closure           map[string]bool
	main              bool
}

// repository indexes every Go package under go/ and sdk/. Packages of the
// repository are named by their directory; other imports are named
// "std:<path>" or "ext:<path>".
type repository struct {
	root     string
	modules  map[string]string // module directory to module path
	packages map[string]*goPackage
}

var moduleLine = regexp.MustCompile(`(?m)^module\s+(\S+)`)

// loadRepository parses the import block of every Go file, whatever its build
// tags, so a tag-gated file cannot hide a banned import.
func loadRepository(root string) (*repository, error) {
	r := &repository{root: root, modules: map[string]string{}, packages: map[string]*goPackage{}}
	var files []string
	for _, top := range []string{"go", "sdk"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			name := d.Name()
			if d.IsDir() {
				if name == "testdata" || name == "vendor" || name == "node_modules" || name[0] == '.' || name[0] == '_' {
					return filepath.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			switch {
			case name == "go.mod":
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				match := moduleLine.FindSubmatch(data)
				if match == nil {
					return fmt.Errorf("%s: no module line", rel)
				}
				r.modules[path.Dir(rel)] = string(match[1])
			case strings.HasSuffix(name, ".go") && name[0] != '.' && name[0] != '_':
				files = append(files, rel)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("walk %s: %w", top, err)
		}
	}
	for _, file := range files {
		if err := r.addFile(file); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *repository) addFile(file string) error {
	set := token.NewFileSet()
	parsed, err := parser.ParseFile(set, filepath.Join(r.root, file), nil, parser.ImportsOnly)
	if err != nil {
		return fmt.Errorf("parse %s: %w", file, err)
	}
	dir := path.Dir(file)
	pkg := r.packages[dir]
	if pkg == nil {
		pkg = &goPackage{prod: map[string]string{}, test: map[string]string{}, xtest: map[string]string{}}
		r.packages[dir] = pkg
	}
	into := pkg.prod
	switch {
	case !strings.HasSuffix(file, "_test.go"):
		pkg.main = pkg.main || parsed.Name.Name == "main"
	case strings.HasSuffix(parsed.Name.Name, "_test"):
		into = pkg.xtest
	default:
		into = pkg.test
	}
	for _, spec := range parsed.Imports {
		value, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return fmt.Errorf("%s: import %s: %w", file, spec.Path.Value, err)
		}
		name := r.importName(value)
		if _, seen := into[name]; !seen {
			into[name] = fmt.Sprintf("%s:%d", file, set.Position(spec.Pos()).Line)
		}
	}
	return nil
}

// importName maps an import path to its repository directory, or tags it as
// standard library or external.
func (r *repository) importName(value string) string {
	best, bestModule := "", ""
	for dir, module := range r.modules {
		if (value == module || strings.HasPrefix(value, module+"/")) && len(module) > len(bestModule) {
			best, bestModule = dir, module
		}
	}
	if bestModule != "" {
		return best + strings.TrimPrefix(value, bestModule)
	}
	first, _, _ := strings.Cut(value, "/")
	if strings.Contains(first, ".") {
		return "ext:" + value
	}
	return "std:" + value
}

// reach returns every import dir reaches through production imports, each
// mapped to the file:line of the first hop.
func (r *repository) reach(dir string) map[string]bool {
	pkg := r.packages[dir]
	if pkg.closure != nil {
		return pkg.closure
	}
	seen := map[string]bool{}
	stack := []string{dir}
	for len(stack) > 0 {
		next := r.packages[stack[len(stack)-1]]
		stack = stack[:len(stack)-1]
		if next == nil {
			continue
		}
		for name := range next.prod {
			if !seen[name] {
				seen[name] = true
				stack = append(stack, name)
			}
		}
	}
	pkg.closure = seen
	return seen
}
