// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gotypecheck

import (
	"context"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph/exactdeadcode"
)

// TestErrorTypeExportedMethodsAndNegativeControls proves B-P1:
//   - On a blocker-free package, exported methods of an error type (Unwrap, Is,
//     As, Timeout, custom exported error hook) receive error-type RootHints and
//     are NOT certified dead under exactdeadcode.
//   - Negative control 1: an unexported uncalled method on the same error type
//     is STILL certified exact-dead.
//   - Negative control 2: Unwrap() on a non-error type is STILL certified
//     exact-dead.
func TestErrorTypeExportedMethodsAndNegativeControls(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/errroots\n\ngo 1.24\n",
		"main.go": `package main

type richErr struct {
	cause error
}

func (e *richErr) Error() string      { return "rich" }
func (e *richErr) Unwrap() error      { return e.cause }
func (e *richErr) Is(target error) bool { return target == e.cause }
func (e *richErr) As(any) bool        { return false }
func (e *richErr) Timeout() bool      { return true }
func (e *richErr) deadPrivate()       {}

type multiErr struct {
	errs []error
}

func (m *multiErr) Error() string   { return "multi" }
func (m *multiErr) Unwrap() []error { return m.errs }

type plainStruct struct{}

func (plainStruct) Unwrap() error { return nil }

func makeErr() error {
	_ = &multiErr{}
	return &richErr{}
}

func main() {
	_ = makeErr()
	_ = plainStruct{}
}
`,
	})

	res, err := Analyze(context.Background(), Options{
		WorktreeRoot: dir,
		IncludeTests: true,
	})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if len(res.Blockers) != 0 {
		t.Fatalf("expected 0 blockers, got %+v", res.Blockers)
	}

	wantErrorRoots := []string{
		"main.go:method:richErr.Unwrap",
		"main.go:method:richErr.Is",
		"main.go:method:richErr.As",
		"main.go:method:richErr.Timeout",
		"main.go:method:multiErr.Unwrap",
	}
	for _, uid := range wantErrorRoots {
		if !hasRoot(res.Roots, uid, "framework_callback_roots", "go.error_type_exported_method") {
			t.Errorf("missing go.error_type_exported_method root for %s; roots=%+v", uid, res.Roots)
		}
	}

	if hasRoot(res.Roots, "main.go:method:richErr.deadPrivate", "framework_callback_roots", "go.error_type_exported_method") {
		t.Errorf("unexported error method richErr.deadPrivate must NOT be rooted")
	}
	if hasRoot(res.Roots, "main.go:method:plainStruct.Unwrap", "framework_callback_roots", "go.error_type_exported_method") {
		t.Errorf("non-error plainStruct.Unwrap must NOT be rooted")
	}

	// End-to-end exactdeadcode certification check: truth.level == exact,
	// only richErr.deadPrivate and plainStruct.Unwrap reported dead.
	snap := buildExactDeadCodeSnapshotForTest(t, dir, res)
	report := exactdeadcode.Evaluate(snap, exactdeadcode.Options{})
	if report.Truth.Level != exactdeadcode.TruthExact {
		t.Fatalf("Truth.Level = %q (blockers=%+v), want exact", report.Truth.Level, report.Analysis.ObservedBlockers)
	}
	var deadUIDs []string
	for _, d := range report.Dead {
		deadUIDs = append(deadUIDs, d.UID)
	}
	sort.Strings(deadUIDs)
	wantDead := []string{
		"main.go:method:plainStruct.Unwrap",
		"main.go:method:richErr.deadPrivate",
	}
	if !slices.Equal(deadUIDs, wantDead) {
		t.Fatalf("exact dead UIDs = %v, want %v", deadUIDs, wantDead)
	}
}

// TestGenericErrorTypeExportedMethodsNotReportedDead proves P1-1:
// generic concrete workspace error types (e.g. type gerr[T any]) receive
// error-type exported-method and builtin error roots so Error()/Unwrap() are
// never certified dead under exactdeadcode, while unexported methods stay dead.
func TestGenericErrorTypeExportedMethodsNotReportedDead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/genericerr\n\ngo 1.24\n",
		"main.go": `package main

type gerr[T any] struct {
	val   T
	cause error
}

func (e *gerr[T]) Error() string  { return "generic" }
func (e *gerr[T]) Unwrap() error  { return e.cause }
func (e *gerr[T]) deadHelper()    {}

func makeGenericErr() error {
	return &gerr[int]{val: 1}
}

func main() {
	_ = makeGenericErr()
}
`,
	})

	res, err := Analyze(context.Background(), Options{
		WorktreeRoot: dir,
		IncludeTests: true,
	})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}
	if len(res.Blockers) != 0 {
		t.Fatalf("expected 0 blockers, got %+v", res.Blockers)
	}
	if !hasRoot(res.Roots, "main.go:method:gerr.Error", "framework_callback_roots", "go.stdlib_or_external_interface_method") {
		t.Errorf("missing error.Error root for generic error type gerr; roots=%+v", res.Roots)
	}
	if !hasRoot(res.Roots, "main.go:method:gerr.Unwrap", "framework_callback_roots", "go.error_type_exported_method") {
		t.Errorf("missing go.error_type_exported_method root for generic gerr.Unwrap; roots=%+v", res.Roots)
	}

	snap := buildExactDeadCodeSnapshotForTest(t, dir, res)
	report := exactdeadcode.Evaluate(snap, exactdeadcode.Options{})
	if report.Truth.Level != exactdeadcode.TruthExact {
		t.Fatalf("Truth.Level = %q (blockers=%+v), want exact", report.Truth.Level, report.Analysis.ObservedBlockers)
	}
	var deadUIDs []string
	for _, d := range report.Dead {
		deadUIDs = append(deadUIDs, d.UID)
	}
	wantDead := []string{"main.go:method:gerr.deadHelper"}
	if !slices.Equal(deadUIDs, wantDead) {
		t.Fatalf("exact dead UIDs = %v, want %v", deadUIDs, wantDead)
	}
}

func TestSynthesizedNonErrorStdlibInterfaces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/stdlibroots\n\ngo 1.24\n",
		"types.go": `package stdlibroots

import (
	"net/http"
	"time"
)

type customWriter struct {
	w http.ResponseWriter
}

func (c *customWriter) Unwrap() http.ResponseWriter      { return c.w }
func (c *customWriter) FlushError() error                { return nil }
func (c *customWriter) SetReadDeadline(time.Time) error  { return nil }
func (c *customWriter) SetWriteDeadline(time.Time) error { return nil }
func (c *customWriter) EnableFullDuplex() error          { return nil }
func (c *customWriter) CloseWrite() error                { return nil }

type flagVal struct{}

func (flagVal) String() string   { return "" }
func (flagVal) Set(string) error { return nil }
func (flagVal) IsBoolFlag() bool { return true }

type zeroCheck struct{}

func (zeroCheck) IsZero() bool { return true }

type jsonThing struct{}

func (jsonThing) MarshalJSON() ([]byte, error) { return nil, nil }
func (jsonThing) UnmarshalJSON([]byte) error   { return nil }
`,
	})

	res, err := Analyze(context.Background(), Options{WorktreeRoot: dir})
	if err != nil {
		t.Fatalf("Analyze returned error: %v", err)
	}

	wantUIDs := []string{
		"types.go:method:customWriter.Unwrap",
		"types.go:method:customWriter.FlushError",
		"types.go:method:customWriter.SetReadDeadline",
		"types.go:method:customWriter.SetWriteDeadline",
		"types.go:method:customWriter.EnableFullDuplex",
		"types.go:method:customWriter.CloseWrite",
		"types.go:method:flagVal.IsBoolFlag",
		"types.go:method:zeroCheck.IsZero",
		"types.go:method:jsonThing.MarshalJSON",
		"types.go:method:jsonThing.UnmarshalJSON",
	}
	for _, uid := range wantUIDs {
		if !hasRoot(res.Roots, uid, "framework_callback_roots", "go.stdlib_or_external_interface_method") {
			t.Errorf("missing stdlib interface root for %s; roots=%+v", uid, res.Roots)
		}
	}
}

func buildExactDeadCodeSnapshotForTest(t *testing.T, dir string, res Result) exactdeadcode.Snapshot {
	t.Helper()
	resolver := newNodeResolver(dir, dir, nil)
	var files []exactdeadcode.FileRecord
	var cov []exactdeadcode.FileCoverage
	var nodes []exactdeadcode.NodeRecord

	for _, rel := range res.CoveredFiles {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, rel, raw, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		resolver.registerFallbackFile(rel, fset, af)
		hash := "hash-" + rel
		files = append(files, exactdeadcode.FileRecord{
			Path:        rel,
			ContentHash: hash,
			Language:    "go",
			Extractor:   "go_ast",
			IsTest:      strings.HasSuffix(rel, "_test.go"),
		})
		cov = append(cov, exactdeadcode.FileCoverage{
			Path:           rel,
			CoverageMethod: exactdeadcode.CoverageCompilerGo,
			ContentHash:    hash,
		})
		for _, sp := range resolver.nodesByPath[rel] {
			nodes = append(nodes, exactdeadcode.NodeRecord{
				UID:       sp.UID,
				Path:      sp.Path,
				Name:      sp.Name,
				Qualified: sp.UID,
				Kind:      sp.Kind,
				Language:  "go",
				Receiver:  sp.Receiver,
				Exported:  sp.Exported,
				IsTest:    sp.IsTest,
				StartLine: sp.StartLine,
				EndLine:   sp.EndLine,
			})
		}
	}

	var edges []exactdeadcode.EdgeRecord
	for _, e := range res.Edges {
		edges = append(edges, exactdeadcode.EdgeRecord{
			SourceUID:        e.SourceUID,
			TargetUID:        e.TargetUID,
			EdgeKind:         e.EdgeKind,
			SourcePath:       e.SourcePath,
			ResolutionMethod: ResolutionMethodCompilerGo,
			Line:             e.Line,
		})
	}
	var roots []exactdeadcode.SymbolRootRecord
	for _, r := range res.Roots {
		roots = append(roots, exactdeadcode.SymbolRootRecord{
			UID:       r.UID,
			Path:      r.Path,
			Category:  r.Category,
			Kind:      r.Kind,
			Framework: r.Framework,
			Detail:    r.Detail,
		})
	}
	var blockers []exactdeadcode.BlockerRecord
	for _, b := range res.Blockers {
		blockers = append(blockers, exactdeadcode.BlockerRecord{
			Path:   b.Path,
			Kind:   b.Kind,
			Line:   b.Line,
			Detail: b.Detail,
		})
	}
	return exactdeadcode.Snapshot{
		Files:    files,
		Coverage: cov,
		Nodes:    nodes,
		Edges:    edges,
		Roots:    roots,
		Blockers: blockers,
	}
}
