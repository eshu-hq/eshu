// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/rules"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

func TestEmbeddedFirstPartyRulePacksPassCorrelationDSLConformance(t *testing.T) {
	t.Parallel()

	root, err := bundledCorrelationDSLDir("")
	if err != nil {
		t.Fatalf("bundledCorrelationDSLDir() error = %v", err)
	}
	repoRoot := filepath.Clean(filepath.Join(root, "..", "..", "..", "..", "..", ".."))
	packsDir := filepath.Join(repoRoot, "go", "internal", "correlation", "rules", "packs")

	entries, err := os.ReadDir(packsDir)
	if err != nil {
		t.Fatalf("ReadDir(%s) error = %v", packsDir, err)
	}
	var diskNames []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		diskNames = append(diskNames, strings.TrimSuffix(entry.Name(), ".yaml"))
	}
	slices.Sort(diskNames)

	specs := firstPartyConformanceSpecs()
	if len(diskNames) != len(specs) {
		t.Fatalf("embedded YAML pack count = %d (%v), want %d", len(diskNames), diskNames, len(specs))
	}
	firstParty := rules.FirstPartyRulePacks()
	if len(firstParty) != len(specs) {
		t.Fatalf("rules.FirstPartyRulePacks() count = %d, want %d", len(firstParty), len(specs))
	}

	for _, spec := range specs {
		spec := spec
		t.Run(spec.name, func(t *testing.T) {
			t.Parallel()

			packPath := filepath.Join(packsDir, spec.name+".yaml")
			raw, err := os.ReadFile(packPath)
			if err != nil {
				t.Fatalf("ReadFile(%s) error = %v", packPath, err)
			}
			decoded, err := pack.Decode(raw)
			if err != nil {
				t.Fatalf("pack.Decode(%s) error = %v", spec.name, err)
			}
			for _, out := range decoded.Outputs {
				switch out.Kind {
				case pack.OutputEdge:
					if !edgetype.IsRegistered(out.Label) {
						t.Fatalf("pack %s edge output %q uses unregistered edge type %q", spec.name, out.Name, out.Label)
					}
				case pack.OutputNode, pack.OutputNodeProperties:
					if out.Label != "" && !graph.IsRegisteredLabel(out.Label) {
						t.Fatalf("pack %s node output %q uses unregistered label %q", spec.name, out.Name, out.Label)
					}
				}
			}

			fixPath := filepath.Join(t.TempDir(), spec.name+".fixtures.yaml")
			fixBytes, err := buildFirstPartyFixturesYAML(packPath, spec)
			if err != nil {
				t.Fatalf("buildFirstPartyFixturesYAML(%s) error = %v", spec.name, err)
			}
			if err := os.WriteFile(fixPath, fixBytes, 0o600); err != nil {
				t.Fatalf("WriteFile(%s) error = %v", fixPath, err)
			}

			report, err := RunCorrelationDSL(context.Background(), CorrelationDSLOptions{
				PackPath:     packPath,
				FixturesPath: fixPath,
			})
			if err != nil {
				t.Fatalf("RunCorrelationDSL(%s) error = %v (checks: %+v)", spec.name, err, report.Checks)
			}
			if !report.Passed() || len(report.Checks) != 6 {
				t.Fatalf("RunCorrelationDSL(%s) report = %+v, want 6/6 passed", spec.name, report)
			}
		})
	}
}

func buildFirstPartyFixturesYAML(packPath string, spec firstPartyConformanceSpec) ([]byte, error) {
	corpus := firstPartyCorpusForSpec(packPath, spec)
	raw, err := yaml.Marshal(corpus)
	if err != nil {
		return nil, fmt.Errorf("marshal corpus: %w", err)
	}
	return raw, nil
}
