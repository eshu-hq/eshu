// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type goTestFlagKind int

const (
	flagNotFlag goTestFlagKind = iota
	flagUnknown
	flagTerminator
	flagRun
	flagValue
	flagBoolean
)

type selectorMatchResult int

const (
	selectorNoMatch selectorMatchResult = iota
	selectorMatched
	selectorError
)

const legacyCargoTestName = "TestDefaultEngineParsePathCargo"

var (
	goTestValueFlags = map[string]bool{
		"C": true, "p": true, "covermode": true, "coverpkg": true,
		"asmflags": true, "buildmode": true, "compiler": true, "exec": true,
		"gccgoflags": true, "gcflags": true, "installsuffix": true, "ldflags": true,
		"mod": true, "modfile": true, "o": true, "overlay": true, "pgo": true,
		"pkgdir": true, "tags": true, "toolexec": true, "bench": true,
		"benchtime": true, "blockprofile": true, "blockprofilerate": true,
		"count": true, "coverprofile": true, "cpu": true, "cpuprofile": true,
		"fuzz": true, "fuzzminimizetime": true, "fuzztime": true, "list": true,
		"memprofile": true, "memprofilerate": true, "mutexprofile": true,
		"mutexprofilefraction": true, "outputdir": true, "parallel": true,
		"shuffle": true, "skip": true, "timeout": true, "trace": true, "vet": true,
	}
	goTestBooleanFlags = map[string]bool{
		"a": true, "artifacts": true, "asan": true, "benchmem": true,
		"buildvcs": true, "c": true, "cover": true, "failfast": true,
		"fullpath": true, "h": true, "help": true, "json": true,
		"linkshared": true, "modcacherw": true, "msan": true, "n": true,
		"race": true, "short": true, "trimpath": true, "v": true,
		"work": true, "x": true,
	}
)

type rustSelectorMatcher struct {
	relocatedNames []string
	cache          map[string]selectorMatchResult
	stderr         io.Writer
}

func newRustSelectorMatcher(sourceRoot string, stderr io.Writer) (*rustSelectorMatcher, error) {
	names, err := loadRelocatedRustTestNames(filepath.Join(sourceRoot, "go", "internal", "parser", "rust"))
	if err != nil {
		return nil, err
	}
	return &rustSelectorMatcher{
		relocatedNames: names,
		cache:          make(map[string]selectorMatchResult),
		stderr:         stderr,
	}, nil
}

func loadRelocatedRustTestNames(dir string) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		return nil, fmt.Errorf("list Rust test sources: %w", err)
	}
	names := make(map[string]struct{})
	for _, p := range paths {
		base := filepath.Base(p)
		if strings.HasPrefix(base, ".") || strings.HasPrefix(base, "_") {
			continue
		}
		// Keep build-constrained tests in the inventory deliberately so
		// documented commands target the child package on every platform.
		file, parseErr := parser.ParseFile(token.NewFileSet(), p, nil, 0)
		if parseErr != nil {
			return nil, fmt.Errorf("parse %s: %w", p, parseErr)
		}
		if file.Name.Name != "rust_test" {
			continue
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !isGoTestName(fn.Name.Name) {
				continue
			}
			if fn.Name.Name == "TestMain" && isGoTestFunc(fn, "M") {
				continue
			}
			if !isGoTestFunc(fn, "T") {
				return nil, fmt.Errorf("%s declares %s with a non-test signature", p, fn.Name.Name)
			}
			names[fn.Name.Name] = struct{}{}
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no external Rust tests found in %s", dir)
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	return ordered, nil
}

func isGoTestName(name string) bool {
	if !strings.HasPrefix(name, "Test") {
		return false
	}
	if len(name) == len("Test") {
		return true
	}
	next, _ := utf8.DecodeRuneInString(name[len("Test"):])
	return !unicode.IsLower(next)
}

func isGoTestFunc(fn *ast.FuncDecl, arg string) bool {
	if fn.Type.TypeParams.NumFields() > 0 ||
		(fn.Type.Results != nil && len(fn.Type.Results.List) > 0) ||
		fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
		return false
	}
	param := fn.Type.Params.List[0]
	if len(param.Names) > 1 {
		return false
	}
	star, ok := param.Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	if ident, ok := star.X.(*ast.Ident); ok && ident.Name == arg {
		return true
	}
	selector, ok := star.X.(*ast.SelectorExpr)
	return ok && selector.Sel.Name == arg
}

func topLevelRunSelector(selector string) string {
	var segment, result, joiner strings.Builder
	classDepth := 0
	parenDepth := 0
	skipRest := false

	for i := 0; i < len(selector); i++ {
		ch := selector[i]
		var next byte
		hasNext := i+1 < len(selector)
		if hasNext {
			next = selector[i+1]
		}
		switch ch {
		case '\\':
			if !skipRest {
				segment.WriteByte(ch)
				if hasNext {
					segment.WriteByte(next)
				}
			}
			i++
		case '[':
			classDepth++
			if !skipRest {
				segment.WriteByte(ch)
			}
		case ']':
			classDepth--
			if classDepth < 0 {
				classDepth = 0
			}
			if !skipRest {
				segment.WriteByte(ch)
			}
		case '(':
			if classDepth == 0 {
				parenDepth++
			}
			if !skipRest {
				segment.WriteByte(ch)
			}
		case ')':
			if classDepth == 0 {
				parenDepth--
			}
			if !skipRest {
				segment.WriteByte(ch)
			}
		case '/':
			if classDepth == 0 && parenDepth == 0 {
				skipRest = true
			} else if !skipRest {
				segment.WriteByte(ch)
			}
		case '|':
			if classDepth == 0 && parenDepth == 0 {
				result.WriteString(joiner.String())
				result.WriteByte('(')
				result.WriteString(segment.String())
				result.WriteByte(')')
				joiner.Reset()
				joiner.WriteByte('|')
				segment.Reset()
				skipRest = false
			} else if !skipRest {
				segment.WriteByte(ch)
			}
		default:
			if !skipRest {
				segment.WriteByte(ch)
			}
		}
	}
	if joiner.Len() > 0 {
		return result.String() + joiner.String() + "(" + segment.String() + ")"
	}
	return segment.String()
}

func classifyGoTestFlag(tok string) goTestFlagKind {
	if tok == "--" {
		return flagTerminator
	}
	if !strings.HasPrefix(tok, "-") {
		return flagNotFlag
	}
	flag, _, _ := strings.Cut(tok, "=")
	flag = strings.TrimPrefix(flag, "-")
	flag = strings.TrimPrefix(flag, "-")
	flag = strings.TrimPrefix(flag, "test.")
	switch {
	case flag == "args":
		return flagTerminator
	case flag == "run":
		return flagRun
	case goTestValueFlags[flag]:
		return flagValue
	case goTestBooleanFlags[flag]:
		return flagBoolean
	default:
		return flagUnknown
	}
}

func isIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func isLiteralAlnumUnderscore(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isIdentChar(s[i]) {
			return false
		}
	}
	return true
}

func (m *rustSelectorMatcher) matchesRelocated(selector string) selectorMatchResult {
	if len(m.relocatedNames) == 0 {
		return selectorError
	}
	top := topLevelRunSelector(selector)
	if res, ok := m.cache[top]; ok {
		return res
	}
	var res selectorMatchResult
	if isLiteralAlnumUnderscore(top) {
		res = selectorNoMatch
		for _, name := range m.relocatedNames {
			if strings.Contains(name, top) {
				res = selectorMatched
				break
			}
		}
		m.cache[top] = res
		return res
	}
	re, err := regexp.Compile(top)
	if err != nil {
		if m.stderr != nil {
			_, _ = fmt.Fprintf(m.stderr, "verify-parser-relationship-kit: could not evaluate documented -run %q (%v)\n", top, err)
		}
		m.cache[top] = selectorError
		return selectorError
	}
	res = selectorNoMatch
	for _, name := range m.relocatedNames {
		if re.MatchString(name) {
			res = selectorMatched
			break
		}
	}
	m.cache[top] = res
	return res
}

func (m *rustSelectorMatcher) matchesLegacyCargo(selector string) selectorMatchResult {
	top := topLevelRunSelector(selector)
	re, err := regexp.Compile(top)
	if err != nil {
		if m.stderr != nil {
			_, _ = fmt.Fprintf(m.stderr, "verify-parser-relationship-kit: could not evaluate documented -run %q (%v)\n", top, err)
		}
		return selectorError
	}
	if re.MatchString(legacyCargoTestName) {
		return selectorMatched
	}
	return selectorNoMatch
}
