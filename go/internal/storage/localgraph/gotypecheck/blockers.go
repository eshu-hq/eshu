// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"regexp"
	"strings"
)

// generatedHeaderPattern matches the standard Go generated-file marker
// defined by https://go.dev/s/generatedcode.
var generatedHeaderPattern = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)

// unmodeledRouterPrefixes lists Go HTTP, RPC, CLI, DI, workflow, GraphQL, and
// ORM/struct-scan frameworks whose handler/callback dispatch is not modeled by
// exactdeadcode.
var unmodeledRouterPrefixes = []string{
	"net/rpc",
	"connectrpc.com/connect",
	"github.com/gorilla/mux",
	"github.com/gorilla/rpc",
	"github.com/julienschmidt/httprouter",
	"github.com/valyala/fasthttp",
	"github.com/go-kit/kit",
	"github.com/urfave/cli",
	"google.golang.org/grpc",
	"go.uber.org/fx",
	"go.uber.org/dig",
	"github.com/google/wire",
	"github.com/hibiken/asynq",
	"go.temporal.io/sdk",
	"github.com/99designs/gqlgen",
	"github.com/jmoiron/sqlx",
	"gorm.io/gorm",
	"entgo.io/ent",
	"github.com/uptrace/bun",
	"github.com/georgysavva/scany",
	"github.com/go-playground/validator",
	"github.com/mitchellh/mapstructure",
	"github.com/spf13/viper",
	"github.com/kelseyhightower/envconfig",
	"github.com/caarlos0/env",
}

// ScanFileAST inspects a Go source file purely via go/parser and comment
// directives so soundness blockers, generated-file markers, and build
// constraints are always detected even when go/types or packages.Load fails.
func ScanFileAST(relPath string, src []byte) FileASTScan {
	scan := FileASTScan{Path: relPath}
	scanRawDirectives(relPath, src, &scan)

	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, relPath, src, parser.ParseComments)
	if file == nil {
		scan.Blockers = dedupSortBlockers(scan.Blockers)
		return scan
	}

	if ast.IsGenerated(file) {
		scan.Generated = true
	}

	hasTaggedStruct := fileHasTaggedStruct(file)
	for _, imp := range file.Imports {
		if imp.Path == nil {
			continue
		}
		importPath := strings.Trim(imp.Path.Value, `"`)
		if importPath == "" {
			continue
		}
		line := fset.Position(imp.Pos()).Line
		classifyImportBlocker(relPath, importPath, line, hasTaggedStruct, &scan)
	}

	scan.Blockers = dedupSortBlockers(scan.Blockers)
	return scan
}

func scanRawDirectives(relPath string, src []byte, scan *FileASTScan) {
	scanner := bufio.NewScanner(bytes.NewReader(src))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	lineNo := 0
	beforePackage := true

	for scanner.Scan() {
		lineNo++
		line := strings.TrimRight(scanner.Text(), "\r")
		leftTrimmed := strings.TrimLeft(line, " \t")
		trimmed := strings.TrimSpace(line)

		if beforePackage {
			if generatedHeaderPattern.MatchString(line) {
				scan.Generated = true
			}
			if constraint.IsGoBuild(trimmed) || constraint.IsPlusBuild(trimmed) {
				scan.HasBuildTags = true
			}
			if trimmed != "" && !strings.HasPrefix(trimmed, "//") && !strings.HasPrefix(trimmed, "/*") {
				beforePackage = false
			}
		}

		if strings.HasPrefix(leftTrimmed, "//go:linkname ") || leftTrimmed == "//go:linkname" {
			scan.Blockers = append(scan.Blockers, Blocker{
				Path:   relPath,
				Kind:   BlockerGoLinkname,
				Line:   lineNo,
				Detail: trimmed,
			})
		}
		if strings.HasPrefix(leftTrimmed, "//go:embed ") || strings.HasPrefix(leftTrimmed, "//go:embed\t") {
			scan.Blockers = append(scan.Blockers, Blocker{
				Path:   relPath,
				Kind:   BlockerGoEmbed,
				Line:   lineNo,
				Detail: trimmed,
			})
		}
		if strings.HasPrefix(leftTrimmed, "//export ") && strings.TrimSpace(strings.TrimPrefix(leftTrimmed, "//export ")) != "" {
			scan.Blockers = append(scan.Blockers, Blocker{
				Path:   relPath,
				Kind:   BlockerCgoUsage,
				Line:   lineNo,
				Detail: trimmed,
			})
		}
	}
}

func classifyImportBlocker(relPath, importPath string, line int, hasTaggedStruct bool, scan *FileASTScan) {
	switch importPath {
	case "reflect":
		scan.Blockers = append(scan.Blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerReflectUsage,
			Line:   line,
			Detail: fmt.Sprintf("import %q", importPath),
		})
	case "unsafe":
		scan.Blockers = append(scan.Blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerUnsafeUsage,
			Line:   line,
			Detail: fmt.Sprintf("import %q", importPath),
		})
	case "plugin":
		scan.Blockers = append(scan.Blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerPluginUsage,
			Line:   line,
			Detail: fmt.Sprintf("import %q", importPath),
		})
	case "C":
		scan.Blockers = append(scan.Blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerCgoUsage,
			Line:   line,
			Detail: `import "C"`,
		})
	case "text/template", "html/template":
		scan.Blockers = append(scan.Blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerTemplateDispatch,
			Line:   line,
			Detail: fmt.Sprintf("import %q", importPath),
		})
	}

	if hasTaggedStruct && isReflectionEncodingImport(importPath) {
		scan.Blockers = append(scan.Blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerEncodingReflection,
			Line:   line,
			Detail: fmt.Sprintf("import %q with tagged struct", importPath),
		})
	}

	if match := matchUnmodeledRouter(importPath); match != "" {
		scan.Blockers = append(scan.Blockers, Blocker{
			Path:   relPath,
			Kind:   BlockerUnmodeledRouter,
			Line:   line,
			Detail: fmt.Sprintf("import %q", importPath),
		})
	}
}

func isReflectionEncodingImport(importPath string) bool {
	switch importPath {
	case "encoding/json", "encoding/xml", "encoding/gob",
		"github.com/BurntSushi/toml", "github.com/pelletier/go-toml":
		return true
	}
	return strings.HasPrefix(importPath, "gopkg.in/yaml.") ||
		strings.HasPrefix(importPath, "github.com/pelletier/go-toml/")
}

func matchUnmodeledRouter(importPath string) string {
	for _, prefix := range unmodeledRouterPrefixes {
		if importPath == prefix || strings.HasPrefix(importPath, prefix+"/") {
			return prefix
		}
	}
	return ""
}

func fileHasTaggedStruct(file *ast.File) bool {
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		if found {
			return false
		}
		st, ok := n.(*ast.StructType)
		if !ok || st.Fields == nil {
			return true
		}
		for _, field := range st.Fields.List {
			if field.Tag != nil && strings.Trim(field.Tag.Value, "`\"") != "" {
				found = true
				return false
			}
		}
		return true
	})
	return found
}
