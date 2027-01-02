// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdkconf "github.com/eshu-hq/eshu-sdk/rulepack/conformance"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

const (
	packSchemaPath         = "../../../../specs/schemas/correlation-pack.v1.schema.json"
	templateRulePackDir    = "../../../../templates/rule-pack"
	templateRulePackFile   = "../../../../templates/rule-pack/packs/example.yaml"
	templateRuleManifest   = "../../../../templates/rule-pack/manifest.yaml"
	templateRuleCorpusFile = "../../../../templates/rule-pack/testdata/corpus.yaml"
	bundledPacksRoot       = "../../correlation/pack/bundled"
	legacyRulesPacksRoot   = "../../correlation/rules/packs"
)

// TestTemplateRulePackEndToEnd validates templates/rule-pack/ across Decode,
// both JSON Schemas, the six-cell correlation-dsl conformance suite,
// rulepack.LoadExternal, and RegisterDomains so the starter cannot drift.
func TestTemplateRulePackEndToEnd(t *testing.T) {
	t.Parallel()

	// 1. Decode and validate against correlation-pack.v1.schema.json.
	packBytes, err := os.ReadFile(templateRulePackFile)
	if err != nil {
		t.Fatalf("read starter pack: %v", err)
	}
	decodedPack, err := pack.Decode(packBytes)
	if err != nil {
		t.Fatalf("pack.Decode(starter): %v", err)
	}
	packSchema := loadJSONSchema(t, packSchemaPath)
	if err := validateJSONSchema(packSchema, packSchema, marshalToGeneric(t, decodedPack), "$"); err != nil {
		t.Fatalf("starter pack violates correlation-pack.v1.schema.json: %v", err)
	}

	// 2. Decode and validate manifest against rule-pack-manifest.v1.schema.json.
	manifestBytes, err := os.ReadFile(templateRuleManifest)
	if err != nil {
		t.Fatalf("read starter manifest: %v", err)
	}
	decodedManifest, err := rulepack.DecodeManifest(manifestBytes)
	if err != nil {
		t.Fatalf("DecodeManifest(starter): %v", err)
	}
	if err := decodedManifest.Validate(); err != nil {
		t.Fatalf("Manifest.Validate(starter): %v", err)
	}
	manifestSchema := loadJSONSchema(t, manifestSchemaPath)
	if err := validateJSONSchema(manifestSchema, manifestSchema, marshalToGeneric(t, decodedManifest), "$"); err != nil {
		t.Fatalf("starter manifest violates rule-pack-manifest.v1.schema.json: %v", err)
	}

	// 3. Run the six-cell correlation-dsl conformance suite.
	report, err := sdkconf.Run(context.Background(), sdkconf.Options{
		PackPath:     templateRulePackFile,
		FixturesPath: templateRuleCorpusFile,
	})
	if err != nil {
		t.Fatalf("correlation-dsl conformance failed: %v (checks: %+v)", err, report.Checks)
	}
	passed, failed, skipped := report.Counts()
	if passed != 6 || failed != 0 || skipped != 0 {
		t.Fatalf("conformance counts = (%d,%d,%d), want (6,0,0); report = %+v", passed, failed, skipped, report)
	}

	// 4. Load through LoadExternal (verifies digest pin, grants, lane, phase) and RegisterDomains.
	compiled, err := rulepack.LoadExternal(templateRulePackDir)
	if err != nil {
		t.Fatalf("rulepack.LoadExternal(templates/rule-pack): %v", err)
	}
	if len(compiled) != 1 || compiled[0].Source != rulepack.SourceExternal {
		t.Fatalf("LoadExternal returned %d packs (%+v), want 1 external pack", len(compiled), compiled)
	}
	undo, err := rulepack.RegisterDomains(compiled)
	if err != nil {
		t.Fatalf("RegisterDomains(templates/rule-pack): %v", err)
	}
	defer undo()
}

// TestYAMLLanguageServerHeadersResolve ensures every bundled pack, first-party
// rules pack, manifest, and starter template YAML file declares a valid
// # yaml-language-server: $schema=... header pointing to the exact committed
// JSON Schema file.
func TestYAMLLanguageServerHeadersResolve(t *testing.T) {
	t.Parallel()

	wantPackSchema, err := filepath.Abs(packSchemaPath)
	if err != nil {
		t.Fatal(err)
	}
	wantManifestSchema, err := filepath.Abs(manifestSchemaPath)
	if err != nil {
		t.Fatal(err)
	}
	packSchema := loadJSONSchema(t, packSchemaPath)
	manifestSchema := loadJSONSchema(t, manifestSchemaPath)

	checkHeader := func(path, wantSchema string, isManifest bool) {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		firstLine, _, _ := strings.Cut(string(raw), "\n")
		const prefix = "# yaml-language-server: $schema="
		if !strings.HasPrefix(firstLine, prefix) {
			t.Errorf("%s: first line %q missing %q header", path, firstLine, prefix)
			return
		}
		rel := strings.TrimSpace(strings.TrimPrefix(firstLine, prefix))
		resolved, err := filepath.Abs(filepath.Join(filepath.Dir(path), rel))
		if err != nil {
			t.Errorf("%s: resolve schema %q: %v", path, rel, err)
			return
		}
		if resolved != wantSchema {
			t.Errorf("%s: $schema resolves to %s, want %s", path, resolved, wantSchema)
			return
		}
		if isManifest {
			m, err := rulepack.DecodeManifest(raw)
			if err != nil {
				t.Errorf("%s: DecodeManifest: %v", path, err)
				return
			}
			if err := validateJSONSchema(manifestSchema, manifestSchema, marshalToGeneric(t, m), "$"); err != nil {
				t.Errorf("%s: violates bound manifest schema: %v", path, err)
			}
			return
		}
		p, err := pack.Decode(raw)
		if err != nil {
			t.Errorf("%s: pack.Decode: %v", path, err)
			return
		}
		if err := validateJSONSchema(packSchema, packSchema, marshalToGeneric(t, p), "$"); err != nil {
			t.Errorf("%s: violates bound correlation-pack schema: %v", path, err)
		}
	}

	// Check bundled manifest and all bundled packs.
	bundledManifest := filepath.Join(bundledPacksRoot, rulepack.ManifestFileName)
	checkHeader(bundledManifest, wantManifestSchema, true)
	bundledCount := 0
	err = filepath.WalkDir(bundledPacksRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return walkErr
		}
		if filepath.Base(path) == rulepack.ManifestFileName {
			return nil
		}
		checkHeader(path, wantPackSchema, false)
		bundledCount++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if bundledCount != 13 {
		t.Errorf("checked %d bundled packs, want 13", bundledCount)
	}

	// Check all 14 first-party correlation/rules/packs YAML files.
	rulePackPaths, err := filepath.Glob(filepath.Join(legacyRulesPacksRoot, "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rulePackPaths) != 14 {
		t.Errorf("found %d rules/packs YAML files, want 14", len(rulePackPaths))
	}
	for _, path := range rulePackPaths {
		checkHeader(path, wantPackSchema, false)
	}

	// Check starter template manifest and pack.
	checkHeader(templateRuleManifest, wantManifestSchema, true)
	checkHeader(templateRulePackFile, wantPackSchema, false)
}
