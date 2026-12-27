// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parser

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestPreScanMatchesParseDeclarationNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		file string
		body string
		keys []string
		want []string
	}{
		{
			name: "javascript",
			file: "sample.js",
			body: `class Greeter {}
function hello() {}
const world = () => world;
	const handlers = { onStart() {}, onStop: function onStop() {} };
	const computedHandlers = { ['health']: () => true, ["ready"]: function ready() {} };
	module.exports.encode = async data => String(data);
	module.exports['validate'] = function validate(data) { return Boolean(data); };
	exports.decorate = function decorate(value) { return value; };
	exports['build'] = () => ({ ok: true });
	export default function exported() {}
			`,
			keys: []string{"functions", "classes"},
			want: []string{"build", "health", "ready", "validate"},
		},
		{
			name: "typescript",
			file: "sample.ts",
			body: `interface Reader {}
abstract class ConfigReader implements Reader {
    load(): void {}
}
function loadConfig() {}
const parseConfig = function parseConfig() {};
`,
			keys: []string{"functions", "classes", "interfaces"},
		},
		{
			name: "php",
			file: "sample.php",
			body: `<?php
interface Reader {}
trait Logs {}
class Greeter implements Reader {
    public function hello(): void {}
}
$anon = new class {
    public function handle(): void {}
};
function bootstrap() {}
`,
			keys: []string{"functions", "classes", "traits", "interfaces"},
		},
		{
			name: "python",
			file: "service.py",
			body: `"""service module"""
class Greeter:
    def build(self):
        return self

class Runner:
    pass

def hello(name):
    return name
`,
			keys: []string{"functions", "classes", "modules"},
		},
	}

	engine, err := DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine() error = %v, want nil", err)
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			repoRoot := t.TempDir()
			sourcePath := filepath.Join(repoRoot, tt.file)
			writeTestFile(t, sourcePath, tt.body)

			payload, err := engine.ParsePath(repoRoot, sourcePath, false, Options{})
			if err != nil {
				t.Fatalf("ParsePath() error = %v, want nil", err)
			}
			want := prescanMapFromPayload(sourcePath, payload, tt.keys...)
			for _, name := range tt.want {
				if _, ok := want[name]; !ok {
					t.Fatalf("ParsePath() declaration names missing %q in %#v", name, want)
				}
			}

			got, err := engine.PreScanRepositoryPaths(repoRoot, []string{sourcePath})
			if err != nil {
				t.Fatalf("PreScanRepositoryPaths() error = %v, want nil", err)
			}
			if !prescanMapsEqual(got, want) {
				t.Fatalf("PreScanRepositoryPaths() = %#v, want names from ParsePath %#v", got, want)
			}
		})
	}
}

func prescanMapFromPayload(sourcePath string, payload map[string]any, keys ...string) map[string][]string {
	results := make(map[string][]string)
	for _, key := range keys {
		items, _ := payload[key].([]map[string]any)
		for _, item := range items {
			name, _ := item["name"].(string)
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			results[filepath.Clean(name)] = append(results[filepath.Clean(name)], sourcePath)
		}
	}
	for _, paths := range results {
		slices.Sort(paths)
	}
	return results
}

func TestPreScanFileResultsAndGoEvidenceHelpersMatchFullPasses(t *testing.T) {
	t.Parallel()

	engine, err := DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine() error = %v", err)
	}
	repoRoot := t.TempDir()
	goModPath := filepath.Join(repoRoot, "go.mod")
	aPath := filepath.Join(repoRoot, "a.go")
	bPath := filepath.Join(repoRoot, "b.go")
	writeTestFile(t, goModPath, "module example.com/test\n\ngo 1.24\n")
	writeTestFile(t, aPath, "package main\ntype Runner interface { Run() }\nfunc NewRunner() Runner { return nil }\n")
	writeTestFile(t, bPath, "package main\nfunc Call(r Runner) { r.Run(); NewRunner().Run() }\n")

	fileResults, _, err := engine.PreScanRepositoryFileResultsSkippingOversize(repoRoot, []string{aPath, bPath}, 1)
	if err != nil {
		t.Fatalf("PreScanRepositoryFileResultsSkippingOversize() error = %v", err)
	}
	if len(fileResults) != 2 {
		t.Fatalf("len(fileResults) = %d, want 2", len(fileResults))
	}

	resolved, err := engine.ResolveGoPrescanPaths(repoRoot, []string{aPath, bPath})
	if err != nil || len(resolved) != 2 {
		t.Fatalf("ResolveGoPrescanPaths() = (%v, %v), want 2 paths", resolved, err)
	}
	evidence, err := engine.PreScanGoFileEvidence(repoRoot, resolved, 1)
	if err != nil {
		t.Fatalf("PreScanGoFileEvidence() error = %v", err)
	}
	retMap := AggregateGoPackageInterfaceReturns(resolved, evidence)
	chained, err := engine.PreScanGoChainedMethodCallRoots(repoRoot, resolved, retMap, 1)
	if err != nil {
		t.Fatalf("PreScanGoChainedMethodCallRoots() error = %v", err)
	}
	incRoots, err := AggregateGoPackageSemanticRoots(repoRoot, resolved, evidence, chained)
	if err != nil {
		t.Fatalf("AggregateGoPackageSemanticRoots() error = %v", err)
	}
	fullRoots, err := engine.PreScanGoPackageSemanticRootsWithWorkers(repoRoot, []string{aPath, bPath}, 1)
	if err != nil {
		t.Fatalf("PreScanGoPackageSemanticRootsWithWorkers() error = %v", err)
	}
	if !reflect.DeepEqual(incRoots, fullRoots) {
		t.Fatalf("incremental semantic roots = %#v, want exact match with full %#v", incRoots, fullRoots)
	}
}
