// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts/encode"
)

func appendBundledCodePacksToCorpus(repoRoot string, corpus *correlationDSLCorpus) error {
	absRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return fmt.Errorf("resolve repo root for bundled code packs: %w", err)
	}
	packsDir := filepath.Join(absRoot, "go", "internal", "correlation", "pack", "bundled", "code")
	entries, err := os.ReadDir(packsDir)
	if err != nil {
		return fmt.Errorf("read bundled code packs dir %s: %w", packsDir, err)
	}

	var diskNames []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		diskNames = append(diskNames, strings.TrimSuffix(entry.Name(), ".yaml"))
	}
	slices.Sort(diskNames)

	builders := map[string]func(string) correlationDSLCorpus{
		"codeowners_ownership":           bundledCodeownersOwnershipCorpus,
		"runtime_declaration_projection": bundledRuntimeDeclarationCorpus,
	}
	wantNames := make([]string, 0, len(builders))
	for name := range builders {
		wantNames = append(wantNames, name)
	}
	slices.Sort(wantNames)
	if !slices.Equal(diskNames, wantNames) {
		return fmt.Errorf("bundled code packs on disk (%v) do not match conformance specs (%v)", diskNames, wantNames)
	}

	for _, name := range wantNames {
		packPath := filepath.Join(packsDir, name+".yaml")
		sub := builders[name](packPath)
		corpus.ValidPacks = append(corpus.ValidPacks, sub.ValidPacks...)
		corpus.Positive = append(corpus.Positive, sub.Positive...)
		corpus.Negative = append(corpus.Negative, sub.Negative...)
		corpus.Ambiguous = append(corpus.Ambiguous, sub.Ambiguous...)
		corpus.Retraction = append(corpus.Retraction, sub.Retraction...)
	}
	return nil
}

func bundledRuntimeDeclarationCorpus(packPath string) correlationDSLCorpus {
	rd1 := correlationDSLFact{
		ID: "rd-1", Kind: "runtime_declaration.version", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"repo_id": "repository:r1", "relative_path": ".nvmrc", "scope_dir": ".",
			"line_number": 1, "order_index": 0, "source_kind": "nvmrc",
			"runtime": "node", "raw_spec": "20", "spec_kind": "exact", "version_major": 20,
		},
	}
	rd2 := correlationDSLFact{
		ID: "rd-2", Kind: "runtime_declaration.version", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"repo_id": "repository:r2", "relative_path": "go.mod", "scope_dir": ".",
			"line_number": 3, "order_index": 0, "source_kind": "go_mod",
			"runtime": "go", "raw_spec": "1.26", "spec_kind": "exact", "version_major": 1, "version_minor": 26,
		},
	}
	rdNeg := correlationDSLFact{
		ID: "rd-neg", Kind: "runtime_declaration.version", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"repo_id": "repository:r1", "relative_path": ".nvmrc", "scope_dir": ".",
			"line_number": 1, "order_index": 0, "source_kind": "nvmrc",
			"runtime": "node", "raw_spec": "20", "spec_kind": "exact", "version_major": -1,
		},
	}
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{
			{
				ID:                "bundled-runtime-declaration-positive",
				Pack:              packPath,
				Facts:             []correlationDSLFact{rd1},
				ExpectIntentKinds: []string{"node", "edge"},
				ExpectTruthLevel:  "derived",
				ExpectState:       "admitted",
			},
		},
		Negative: []correlationDSLCase{
			{
				ID:          "bundled-runtime-declaration-negative-version-major",
				Pack:        packPath,
				Facts:       []correlationDSLFact{rdNeg},
				ExpectState: "missing_evidence",
			},
		},
		Retraction: []correlationDSLRetract{
			{
				ID:             "bundled-runtime-declaration-retract",
				Pack:           packPath,
				InitialFacts:   []correlationDSLFact{rd1, rd2},
				RemainingFacts: []correlationDSLFact{rd2},
				RetractLeftID:  "rd-1",
				SiblingLeftID:  "rd-2",
				ExpectedRetractionKey: encode.StableID("RuntimeDeclaration", map[string]any{
					"line_number": "1", "order_index": "0", "relative_path": ".nvmrc",
					"repo_id": "repository:r1", "runtime": "node",
				}),
			},
		},
	}
}

func bundledCodeownersOwnershipCorpus(packPath string) correlationDSLCorpus {
	co1 := correlationDSLFact{
		ID: "co-1", Kind: "codeowners.ownership", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"repo_id": "repository:r1", "source_path": ".github/CODEOWNERS",
			"pattern": "*.go", "order_index": 1, "owners": []any{"@org/platform"},
		},
	}
	co1Later := correlationDSLFact{
		ID: "co-2", Kind: "codeowners.ownership", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"repo_id": "repository:r1", "source_path": ".github/CODEOWNERS",
			"pattern": "*.go", "order_index": 5, "owners": []any{"@org/platform"},
		},
	}
	co2 := correlationDSLFact{
		ID: "co-3", Kind: "codeowners.ownership", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"repo_id": "repository:r2", "source_path": ".github/CODEOWNERS",
			"pattern": "*.md", "order_index": 2, "owners": []any{"@org/docs"},
		},
	}
	coBad := correlationDSLFact{
		ID: "co-bad", Kind: "codeowners.ownership", ScopeID: correlationDSLWriterScope,
		Attributes: map[string]any{
			"repo_id": "repository:r1", "source_path": ".github/CODEOWNERS",
			"pattern": "*.txt", "order_index": -1, "owners": []any{"@org/bad"},
		},
	}
	return correlationDSLCorpus{
		ValidPacks: []string{packPath},
		Positive: []correlationDSLCase{
			{
				ID:                "bundled-codeowners-ownership-positive",
				Pack:              packPath,
				Facts:             []correlationDSLFact{co1, co1Later},
				ExpectIntentKinds: []string{"node", "edge"},
				ExpectTruthLevel:  "derived",
				ExpectState:       "admitted",
			},
		},
		Negative: []correlationDSLCase{
			{
				ID:          "bundled-codeowners-ownership-negative-order-index",
				Pack:        packPath,
				Facts:       []correlationDSLFact{coBad},
				ExpectState: "rejected",
			},
		},
		Retraction: []correlationDSLRetract{
			{
				ID:             "bundled-codeowners-ownership-retract",
				Pack:           packPath,
				InitialFacts:   []correlationDSLFact{co1, co2},
				RemainingFacts: []correlationDSLFact{co2},
				RetractLeftID:  "co-1",
				SiblingLeftID:  "co-3",
				ExpectedRetractionKey: encode.StableID("codeowners_edge", map[string]any{
					"owner": "@org/platform", "pattern": "*.go",
					"repo_id": "repository:r1", "source_path": ".github/CODEOWNERS",
				}),
			},
		},
	}
}
