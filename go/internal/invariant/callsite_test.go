// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariant

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// invariantImportPath is the module path production code imports to reach
// the Always/Never assertions. The scan resolves the local binding per
// file, so an aliased import (inv "…/invariant") is checked the same way.
const invariantImportPath = "github.com/eshu-hq/eshu/go/internal/invariant"

// invariantRepoRoot is the repository root relative to this package
// directory, mirroring the repoRoot constant in go/internal/invariants.
const invariantRepoRoot = "../../.."

// minInvariantConstantCalls floors the closed set the scan must observe: one
// constant-name Always call per production site. A removed or converted call
// site drops the count and fails the test instead of passing vacuously.
// The four sites are semanticqueue.Retry, repositoryidentity.CanonicalRepositoryID,
// storage/postgres activation ClaimProducerActivation, and storage/postgres
// projector ProjectorQueue.claimOnce.
const minInvariantConstantCalls = 4

// invariantCallsiteProblems scans the non-test Go files under <root>/go
// outside go/internal/invariant and reports every call that breaks the
// closed Name set: an invariant.Name(...) conversion (any argument — a name
// must be a Name constant, never a conversion) and an invariant.Always/Never
// call whose name argument is a raw string literal. Test files are exempt:
// they legitimately convert Name("invariant.test_*") probes. Files under
// go/internal/invariant are exempt: that package declares the type.
//
// It also returns the number of constant-name Always/Never calls observed,
// so the repo-wide test fails closed when the scan looks at nothing.
func invariantCallsiteProblems(root string) (findings []string, constantCalls int, err error) {
	goRoot := filepath.Join(root, "go")
	err = filepath.WalkDir(goRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if path != goRoot && (name == "testdata" || name == "vendor" || name == "node_modules" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, "go/internal/invariant/") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(raw, []byte("invariant")) {
			return nil
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, path, raw, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("parse %s: %w", rel, err)
		}
		bound := map[string]bool{}
		dotImport := false
		for _, spec := range parsed.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return fmt.Errorf("%s: unquote import: %w", rel, err)
			}
			if imp != invariantImportPath {
				continue
			}
			switch {
			case spec.Name == nil:
				bound["invariant"] = true
			case spec.Name.Name == ".":
				dotImport = true
			case spec.Name.Name == "_":
				// Side-effect import: no callable binding.
			default:
				bound[spec.Name.Name] = true
			}
		}
		if len(bound) == 0 && !dotImport {
			return nil
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			at := fmt.Sprintf("%s:%d", rel, fset.Position(call.Pos()).Line)
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				id, ok := sel.X.(*ast.Ident)
				if !ok || !bound[id.Name] {
					return true
				}
				switch sel.Sel.Name {
				case "Name":
					findings = append(findings, fmt.Sprintf("%s calls %s.Name(...) conversion; pass a Name constant (NameX), never a conversion", at, id.Name))
				case "Always", "Never":
					if len(call.Args) < 2 {
						return true
					}
					if lit, ok := call.Args[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						findings = append(findings, fmt.Sprintf("%s passes raw string literal %s to invariant.%s; pass a Name constant (NameX)", at, lit.Value, sel.Sel.Name))
					} else {
						constantCalls++
					}
				}
				return true
			}
			if id, ok := call.Fun.(*ast.Ident); ok && dotImport {
				switch id.Name {
				case "Name":
					findings = append(findings, fmt.Sprintf("%s calls Name(...) conversion; pass a Name constant (NameX), never a conversion", at))
				case "Always", "Never":
					if len(call.Args) < 2 {
						return true
					}
					if lit, ok := call.Args[1].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						findings = append(findings, fmt.Sprintf("%s passes raw string literal %s to %s; pass a Name constant (NameX)", at, lit.Value, id.Name))
					} else {
						constantCalls++
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	slices.Sort(findings)
	return findings, constantCalls, nil
}

// writeInvariantTree writes a throwaway module subtree and returns its root,
// mirroring the writeTree helper in go/internal/invariants without importing
// it (this package stays standard-library-only).
func writeInvariantTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// TestInvariantNameCallsiteFixtures proves the scanner fires on both evasion
// shapes and stays silent on the exempt and legitimate shapes.
func TestInvariantNameCallsiteFixtures(t *testing.T) {
	t.Parallel()
	const prodImport = "import \"github.com/eshu-hq/eshu/go/internal/invariant\"\n"
	tests := []struct {
		name      string
		files     map[string]string
		want      string // substring of a finding; empty means clean
		wantCalls int
	}{
		{
			name: "constant call site is clean",
			files: map[string]string{
				"go/p/p.go": "package p\n\n" + prodImport + "\nfunc Check(ok bool) {\n\tinvariant.Always(ok, invariant.NameSemanticQueueAttemptCountMonotonic)\n}\n",
			},
			wantCalls: 1,
		},
		{
			name: "Name conversion fires",
			files: map[string]string{
				"go/p/p.go": "package p\n\n" + prodImport + "\nfunc Check(ok bool) {\n\tinvariant.Always(ok, invariant.Name(\"typo.undocumented\"))\n}\n",
			},
			want:      "go/p/p.go:6 calls invariant.Name(...) conversion",
			wantCalls: 1,
		},
		{
			name: "raw literal to Always fires",
			files: map[string]string{
				"go/p/p.go": "package p\n\n" + prodImport + "\nfunc Check(ok bool) {\n\tinvariant.Always(ok, \"semanticqueue.attempt_count_monotonic\")\n}\n",
			},
			want: `go/p/p.go:6 passes raw string literal "semanticqueue.attempt_count_monotonic" to invariant.Always`,
		},
		{
			name: "raw literal to Never fires",
			files: map[string]string{
				"go/p/p.go": "package p\n\n" + prodImport + "\nfunc Check(bad bool) {\n\tinvariant.Never(bad, \"typo.undocumented\")\n}\n",
			},
			want: "go/p/p.go:6 passes raw string literal",
		},
		{
			name: "aliased import fires",
			files: map[string]string{
				"go/p/p.go": "package p\n\nimport inv \"github.com/eshu-hq/eshu/go/internal/invariant\"\n\nfunc Check(ok bool) {\n\tinv.Always(ok, \"typo.undocumented\")\n}\n",
			},
			want: "go/p/p.go:6 passes raw string literal",
		},
		{
			name: "aliased Name conversion fires",
			files: map[string]string{
				"go/p/p.go": "package p\n\nimport inv \"github.com/eshu-hq/eshu/go/internal/invariant\"\n\nfunc Check(ok bool) {\n\tinv.Always(ok, inv.Name(\"typo.undocumented\"))\n}\n",
			},
			want:      "go/p/p.go:6 calls inv.Name(...) conversion",
			wantCalls: 1,
		},
		{
			name: "dot import fires",
			files: map[string]string{
				"go/p/p.go": "package p\n\nimport . \"github.com/eshu-hq/eshu/go/internal/invariant\"\n\nfunc Check(ok bool) {\n\tAlways(ok, \"typo.undocumented\")\n}\n",
			},
			want: "go/p/p.go:6 passes raw string literal",
		},
		{
			name: "test file with conversions is exempt",
			files: map[string]string{
				"go/p/p.go":      "package p\n",
				"go/p/p_test.go": "package p\n\n" + prodImport + "\nfunc Check(ok bool) {\n\tinvariant.Always(ok, invariant.Name(\"invariant.test_probe\"))\n\tinvariant.Never(!ok, \"invariant.test_probe\")\n}\n",
			},
		},
		{
			name: "invariant package itself is exempt",
			files: map[string]string{
				"go/internal/invariant/extra.go": "package invariant\n\nfunc Check(ok bool) {\n\tAlways(ok, Name(\"invariant.test_probe\"))\n}\n",
			},
		},
		{
			name: "other package Name method is clean",
			files: map[string]string{
				"go/p/p.go": "package p\n\nimport other \"example.com/other\"\n\nfunc Check(ok bool) {\n\t_ = other.Name(\"x\")\n}\n",
			},
		},
		{
			name: "reporter wiring is clean",
			files: map[string]string{
				"go/p/p.go": "package p\n\n" + prodImport + "\nfunc Wire() {\n\tinvariant.SetViolationReporter(nil)\n}\n",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			findings, calls, err := invariantCallsiteProblems(writeInvariantTree(t, tt.files))
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(findings, "\n")
			if tt.want == "" && got != "" {
				t.Fatalf("findings = %q, want none", got)
			}
			if tt.want != "" && !strings.Contains(got, tt.want) {
				t.Fatalf("findings = %q, want it to contain %q", got, tt.want)
			}
			if calls != tt.wantCalls {
				t.Fatalf("constantCalls = %d, want %d", calls, tt.wantCalls)
			}
		})
	}
}

// TestInvariantNameCallsitesClosedSet enforces the closed Name set at every
// production call site: no invariant.Name(...) conversion and no raw string
// literal name argument to invariant.Always/Never in non-test Go files
// outside go/internal/invariant. The constant-call floor proves the scan
// observes the four production sites instead of passing over an empty tree.
func TestInvariantNameCallsitesClosedSet(t *testing.T) {
	t.Parallel()
	findings, calls, err := invariantCallsiteProblems(invariantRepoRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range findings {
		t.Error(finding)
	}
	if calls < minInvariantConstantCalls {
		t.Errorf("observed %d constant-name Always/Never calls, want at least %d; the scan looked at nothing", calls, minInvariantConstantCalls)
	}
	t.Logf("observed %d constant-name Always/Never calls with %d findings", calls, len(findings))
}
