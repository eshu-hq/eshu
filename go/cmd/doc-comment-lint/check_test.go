// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

var checkSource = `package p

// Good returns the answer.
func Good() int { return 1 }

// Bad ...
func Bad() int { return 2 }

// ` + marker + `
type Todo struct{}

// Widget is a thing.
type Widget struct{}

// Run ...
func (Widget) Run() {}

// run ...
func (Widget) run() {}

// hidden ...
func hidden() {}

type widget struct{}

// Exported ...
func (widget) Exported() {}

// ExportedPtr ...
func (*widget) ExportedPtr() {}

// Group ...
const (
	A = 1
	B = 2
)

// Name
var Name = "x"

func Undocumented() {}
`

func parseSource(t *testing.T) (*token.FileSet, []finding) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", checkSource, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return fset, checkFile(fset, f, func(int) bool { return true })
}

func TestCheckFileFlagsFillerDocsOnly(t *testing.T) {
	t.Parallel()
	_, got := parseSource(t)
	names := map[string]bool{}
	for _, f := range got {
		names[f.Name] = true
	}
	for _, want := range []string{"Bad", "Todo", "Run", "A", "Name"} {
		if !names[want] {
			t.Errorf("missing finding for %s; got %v", want, got)
		}
	}
	for _, notWant := range []string{"Good", "Widget", "run", "hidden", "Undocumented", "Exported", "ExportedPtr"} {
		if names[notWant] {
			t.Errorf("unexpected finding for %s; got %v", notWant, got)
		}
	}
}

func TestCheckFileSkipsUntouchedDecls(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", checkSource, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	// Only the lines of Bad (doc on line 6, decl on line 7) are touched.
	got := checkFile(fset, f, func(line int) bool { return line == 7 })
	if len(got) != 1 || got[0].Name != "Bad" {
		t.Fatalf("checkFile touched-only = %v, want exactly Bad", got)
	}
	if !strings.Contains(got[0].String(), "p.go:7") {
		t.Errorf("finding %q should point at the declaration line", got[0].String())
	}
}
