// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"go/ast"
	"slices"
	"testing"
)

// frozenCoreBlockedSymbols pins the envelope boundary: these symbols of
// go/internal/reducer/supplychain/core can never enter Layer 0
// (go/internal/contract/**). The storage inversion is complete (the
// allowlist is empty, the ceiling is zero): the envelope-bearing views live
// in go/internal/facts/supply/impact, the neutral symbols moved into
// go/internal/contract/model/supply, and the seams below stay upper-side
// because they name fact envelopes or the deep facts parse chain:
//
//   - ExtractAssetKeys and ExtractVulnCatalogKeys run the deep facts parse
//     chain (collector payloads into asset/vulnerability keys).
//   - AuthorizedSupplyChainImpactLoad,
//     AuthorizedSupplyChainImpactEvidenceLoader, and
//     AuthorizedStaticSupplyChainImpactExpansion authorize against live
//     reachability folds.
//   - GoReachabilityEvidence folds *reach.FileReachabilityFold evidence, a
//     reducer-only computation.
//   - SupplyChainImpactCatalogAssetIndexPort and ManifestDependencyView carry
//     []facts.Envelope DTOs, which Layer 0 must not depend on.
//   - DecodeTypedFileEnvelope and AppendEvidenceFactIDs decode the envelope;
//     their storage callers compose the Layer 0 decode primitives instead.
var frozenCoreBlockedSymbols = []string{
	"AppendEvidenceFactIDs",
	"AuthorizedStaticSupplyChainImpactExpansion",
	"AuthorizedSupplyChainImpactEvidenceLoader",
	"AuthorizedSupplyChainImpactLoad",
	"DecodeTypedFileEnvelope",
	"ExtractAssetKeys",
	"ExtractVulnCatalogKeys",
	"GoReachabilityEvidence",
	"ManifestDependencyView",
	"SupplyChainImpactCatalogAssetIndexPort",
}

// exportedDeclNames returns the exported top-level declarations (types,
// funcs, consts, vars) of the parsed files, skipping test files.
func exportedDeclNames(files []sourceFile) map[string]bool {
	names := map[string]bool{}
	for _, file := range files {
		if file.isTest() {
			continue
		}
		for _, decl := range file.ast.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Name != nil && ast.IsExported(d.Name.Name) {
					names[d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if ast.IsExported(s.Name.Name) {
							names[s.Name.Name] = true
						}
					case *ast.ValueSpec:
						for _, name := range s.Names {
							if ast.IsExported(name.Name) {
								names[name.Name] = true
							}
						}
					}
				}
			}
		}
	}
	return names
}

// TestFrozenCoreRefsStayBlocked pins the envelope boundary of the completed
// storage upward-import inversion: none of the envelope-bound core symbols
// may ever be duplicated into go/internal/contract/model/supply (that fork
// would let storage drift off the single core implementation), and every
// blocked symbol must still resolve in core (so the pin cannot go stale
// through a quiet rename).
func TestFrozenCoreRefsStayBlocked(t *testing.T) {
	t.Parallel()

	supplyFiles, err := goFiles(repoRoot, "go/internal/contract/model/supply", false)
	if err != nil {
		t.Fatal(err)
	}
	supplyExports := exportedDeclNames(supplyFiles)
	for _, symbol := range frozenCoreBlockedSymbols {
		if supplyExports[symbol] {
			t.Errorf("blocked core symbol %s is duplicated in go/internal/contract/model/supply; the frozen storage pairs must keep their single core implementation", symbol)
		}
	}

	coreFiles, err := goFiles(repoRoot, "go/internal/reducer/supplychain/core", false)
	if err != nil {
		t.Fatal(err)
	}
	coreExports := exportedDeclNames(coreFiles)
	var missing []string
	for _, symbol := range frozenCoreBlockedSymbols {
		if !coreExports[symbol] {
			missing = append(missing, symbol)
		}
	}
	if len(missing) != 0 {
		slices.Sort(missing)
		t.Errorf("blocked symbols no longer declared in supplychain/core (renamed or moved — update the pin deliberately): %v", missing)
	}
}
