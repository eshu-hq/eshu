// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/contract"
	packcontract "github.com/eshu-hq/eshu/go/tools/internal/correlation/pack/contract"
)

// discoverAndValidatePacks loads correlation-pack/v1 packs from packsDir (or
// the canonical bundled pack directory when empty), validates every pack
// against the discovered fact families, JSON Schemas (when factschemaModDir is
// set), graph labels/identity keys, edge types, and truth ceilings, and
// synthesizes contract.Bind entries for each pack's consumed fact kinds.
func discoverAndValidatePacks(
	repoRoot, packsDir, factschemaModDir string,
	families []discoveredFamily,
	diags *diagnostics,
) ([]packcontract.DiscoveredPack, []discoveredBinding) {
	packs, err := packcontract.DiscoverPacks(repoRoot, packsDir)
	if err != nil {
		posFile := packsDir
		if strings.TrimSpace(posFile) == "" {
			posFile = packcontract.DefaultPacksRelDir
		}
		diags.addf(sourcePos{file: filepath.ToSlash(posFile), line: 1}, "%v; ACTION: fix the correlation-pack/v1 document", err)
		return nil, nil
	}
	if len(packs) == 0 {
		return nil, nil
	}

	factKinds := buildFactKindInfoMap(families)
	schemaDir := ""
	if strings.TrimSpace(factschemaModDir) != "" {
		schemaDir = filepath.Join(factschemaModDir, "schema")
	}
	violations, valErr := packcontract.ValidatePacks(packs, packcontract.ValidateOptions{
		FactKinds: factKinds,
		SchemaDir: schemaDir,
	})
	if valErr != nil {
		diags.addf(sourcePos{file: packcontract.DefaultPacksRelDir, line: 1}, "validate correlation packs: %v; ACTION: fix pack validation inputs", valErr)
		return packs, nil
	}
	for _, v := range violations {
		diags.addf(sourcePos{file: v.PackPath, line: 1}, "correlation-pack/v1 (%s) [%s]: %s; ACTION: align the pack with the registered fact-kind, JSON Schema, and graph contracts", v.Location, v.Kind, v.Message)
	}

	activeManifestPaths := loadActiveRulePackManifestPaths(repoRoot, packsDir, diags)

	var packBindings []discoveredBinding
	for _, dp := range packs {
		byFamily := map[string][]string{}
		for _, in := range dp.Pack.Inputs {
			info, ok := factKinds[in.FactKind]
			if !ok {
				continue
			}
			byFamily[info.FamilyID] = append(byFamily[info.FamilyID], in.FactKind)
		}
		familyIDs := make([]string, 0, len(byFamily))
		for famID := range byFamily {
			familyIDs = append(familyIDs, famID)
		}
		sort.Strings(familyIDs)
		packName := sanitizePackBindingName(dp.Pack.Metadata.Name)
		isActive := activeManifestPaths[filepath.ToSlash(dp.RelPath)]
		for _, famID := range familyIDs {
			kinds := sortedUnique(byFamily[famID])
			bindName := packName
			if len(familyIDs) > 1 {
				bindName = sanitizePackBindingName(dp.Pack.Metadata.Name + "_" + famID)
			}
			packBindings = append(packBindings, discoveredBinding{
				binding: contract.Binding{
					ID:       "pack/" + bindName,
					FamilyID: famID,
					Kinds:    kinds,
				},
				pos:            sourcePos{file: dp.RelPath, line: 1},
				isPack:         true,
				manifestActive: isActive,
				packPath:       dp.RelPath,
				packName:       dp.Pack.Metadata.Name,
			})
		}
	}
	sort.Slice(packBindings, func(i, j int) bool { return packBindings[i].binding.ID < packBindings[j].binding.ID })
	return packs, packBindings
}

// loadActiveRulePackManifestPaths reads <packsDir>/manifest.yaml (when present)
// and returns the set of repo-relative pack paths actively registered to run
// on DeclarativeRulePackHandler. A missing manifest.yaml returns an empty map
// so un-manifested packs do not count as active reducer consumers.
func loadActiveRulePackManifestPaths(repoRoot, packsDir string, diags *diagnostics) map[string]bool {
	relDir := strings.TrimSpace(packsDir)
	if relDir == "" {
		relDir = packcontract.DefaultPacksRelDir
	}
	absDir := relDir
	if !filepath.IsAbs(absDir) {
		absDir = filepath.Join(repoRoot, filepath.FromSlash(relDir))
	}
	root, err := os.OpenRoot(absDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		diags.addf(sourcePos{file: filepath.ToSlash(filepath.Join(relDir, "manifest.yaml")), line: 1}, "open rule-pack manifest directory: %v; ACTION: fix manifest.yaml", err)
		return nil
	}
	defer func() { _ = root.Close() }()
	raw, err := root.ReadFile("manifest.yaml")
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		diags.addf(sourcePos{file: filepath.ToSlash(filepath.Join(relDir, "manifest.yaml")), line: 1}, "read rule-pack manifest: %v; ACTION: fix manifest.yaml", err)
		return nil
	}
	var doc struct {
		Packs []struct {
			File   string `yaml:"file"`
			Domain string `yaml:"domain"`
		} `yaml:"packs"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		diags.addf(sourcePos{file: filepath.ToSlash(filepath.Join(relDir, "manifest.yaml")), line: 1}, "parse rule-pack manifest: %v; ACTION: fix manifest.yaml syntax", err)
		return nil
	}
	active := make(map[string]bool, len(doc.Packs))
	for _, entry := range doc.Packs {
		f := strings.TrimSpace(entry.File)
		d := strings.TrimSpace(entry.Domain)
		if f == "" || d == "" {
			continue
		}
		full := filepath.Join(absDir, filepath.FromSlash(f))
		if rel, relErr := filepath.Rel(repoRoot, full); relErr == nil {
			active[filepath.ToSlash(rel)] = true
		}
	}
	return active
}

func buildFactKindInfoMap(families []discoveredFamily) map[string]packcontract.FactKindInfo {
	out := make(map[string]packcontract.FactKindInfo)
	for _, fam := range families {
		f := fam.family
		for _, k := range f.Kinds {
			version := strings.TrimSpace(k.SchemaVersion)
			if version == "" {
				version = strings.TrimSpace(f.SchemaVersion)
			}
			schema := strings.TrimSpace(k.PayloadSchema)
			if schema == "" {
				schema = strings.TrimSpace(f.PayloadSchema)
			}
			out[k.Kind] = packcontract.FactKindInfo{
				Kind:            k.Kind,
				FamilyID:        f.ID,
				SchemaVersion:   version,
				AdmissionExempt: f.AdmissionExempt,
				TruthProfile:    facts.FactKindTruthProfile(strings.TrimSpace(f.TruthProfile)),
				PayloadSchema:   schema,
			}
		}
	}
	return out
}

// sanitizePackBindingName strips any whole-word "pack" token so the generated
// shard path bindings/pack/<name>.yaml never trips the filename-stutter guard.
func sanitizePackBindingName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	name = strings.ReplaceAll(name, "-", "_")
	parts := strings.Split(name, "_")
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "pack" {
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) == 0 {
		return "rule"
	}
	return strings.Join(kept, "_")
}

// renderRetractablePackSurfacesGo renders the generated Go file feeding
// correlation-pack/v1 emitted node labels and edge types into
// internal/storage/cypher.RetractableNodeEntityLabels() and
// RetractableEdgeTypes().
func renderRetractablePackSurfacesGo(packs []packcontract.DiscoveredPack) ([]byte, error) {
	nodeLabels, edgeTypes := packcontract.RetractableSurfaces(packs)
	var buf bytes.Buffer
	buf.WriteString("// SPDX-License-Identifier: MIT\n")
	buf.WriteString("// Copyright (c) 2025-2026 eshu-hq\n")
	buf.WriteString("//\n")
	buf.WriteString("// Code generated by go/tools/cmd/fact-kind-registry; DO NOT EDIT.\n")
	buf.WriteString("// Source-of-truth: correlation-pack/v1 YAML packs under go/internal/correlation/pack/bundled.\n\n")
	buf.WriteString("package cypher\n\n")
	buf.WriteString("import \"github.com/eshu-hq/eshu/go/internal/graph/edgetype\"\n\n")
	buf.WriteString("// correlationPackRetractNodeLabels lists graph node labels emitted by\n")
	buf.WriteString("// bundled correlation-pack/v1 packs, folded into RetractableNodeEntityLabels().\n")
	if len(nodeLabels) == 0 {
		buf.WriteString("var correlationPackRetractNodeLabels []string\n\n")
	} else {
		buf.WriteString("var correlationPackRetractNodeLabels = []string{\n")
		for _, label := range nodeLabels {
			fmt.Fprintf(&buf, "\t%q,\n", label)
		}
		buf.WriteString("}\n\n")
	}
	buf.WriteString("// correlationPackRetractEdgeTypes lists graph edge types emitted by\n")
	buf.WriteString("// bundled correlation-pack/v1 packs, folded into RetractableEdgeTypes().\n")
	if len(edgeTypes) == 0 {
		buf.WriteString("var correlationPackRetractEdgeTypes []edgetype.EdgeType\n")
	} else {
		buf.WriteString("var correlationPackRetractEdgeTypes = []edgetype.EdgeType{\n")
		for _, edgeType := range edgeTypes {
			fmt.Fprintf(&buf, "\tedgetype.EdgeType(%q),\n", edgeType)
		}
		buf.WriteString("}\n")
	}
	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return nil, fmt.Errorf("format generated retractable pack surfaces Go: %w", err)
	}
	return formatted, nil
}
