// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	packcontract "github.com/eshu-hq/eshu/go/tools/internal/correlation/pack/contract"
)

const fixturePackYAML = `api_version: correlation-pack/v1
metadata:
  name: test_logs_pack
  version: 1.0.0
  domain: test_materialization
tie_policy: abstain_ambiguous
truth_ceiling: derived
limits:
  max_rules: 16
  max_matches: 4
  max_for_each: 16
  max_intents: 1000
  max_expression_depth: 6
  max_input_facts: 10000
inputs:
  - name: src
    fact_kind: test_resource
    schema_version: 1.0.0
rules:
  - name: extract_key
    kind: extract_key
    input: src
    key: {ref: fact.attributes.arn}
  - name: match_self
    kind: match
    left: extract_key
    max_matches: 1
  - name: admit_self
    kind: admit
    match: match_self
    when: {op: exists, left: {ref: left.attributes.arn}}
    confidence: 0.9
    min_confidence: 0.8
  - name: derive_self
    kind: derive
    from: admit_self
    emit: [logs-edge]
outputs:
  - name: logs-edge
    kind: edge
    label: LOGS_TO
    from: {ref: left.attributes.arn}
    to: {ref: left.attributes.arn}
    truth_level: derived
retraction:
  key: {ref: left.id}
`

func TestCorrelationPackIntegrationInFactKindRegistry(t *testing.T) {
	t.Parallel()

	t.Run("pack binding renders distinct pack shard and pack_bindings list without mixing into reducer_bindings", func(t *testing.T) {
		t.Parallel()
		files := fixtureFiles()
		files["go/internal/facts/cloud/fam.go"] = strings.ReplaceAll(fixtureFamily,
			`{Kind: "test_resource", PayloadSchemaDisposition: "pending_sdk_bump", PayloadSchemaReason: "fixture"},`,
			`{Kind: "test_resource", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/test_resource.v1.schema.json"},`)
		files["go/internal/correlation/pack/bundled/test/test_logs_pack.yaml"] = fixturePackYAML
		root := writeFixtureTree(t, files)
		sdkDir := t.TempDir()
		if err := writeTestFile(t, filepath.Join(sdkDir, "schema", "test_resource.v1.schema.json"), `{"type":"object","properties":{"arn":{"type":"string"}}}`); err != nil {
			t.Fatal(err)
		}

		families, bindings, diags := discoverDeclarations(root, filepath.Join(root, "go"))
		packs, packBindings := discoverAndValidatePacks(root, "", sdkDir, families, &diags)
		bindings = append(bindings, packBindings...)
		diags = append(diags, validateContracts(root, sdkDir, families, bindings)...)
		if err := diags.err(); err != nil {
			t.Fatalf("expected valid correlation-pack + Go reducer binding to pass cleanly, got:\n%v", err)
		}
		if len(packs) != 1 {
			t.Fatalf("discovered packs = %d, want 1", len(packs))
		}
		if len(packBindings) != 1 || packBindings[0].binding.ID != "pack/test_logs" {
			t.Fatalf("packBindings = %+v, want single binding pack/test_logs", packBindings)
		}

		shards, err := renderShards(families, bindings, []registryEntry{{family: "test"}})
		if err != nil {
			t.Fatalf("renderShards() error = %v", err)
		}
		byPath := map[string]string{}
		for _, s := range shards {
			byPath[s.rel] = string(s.data)
		}

		packShard, ok := byPath["specs/generated/fact-kind-registry-contracts.d/bindings/pack/test_logs.yaml"]
		if !ok {
			t.Fatalf("missing pack binding shard; rendered keys = %v", byPath)
		}
		for _, want := range []string{
			"binding_kind: correlation_pack",
			"pack_path: go/internal/correlation/pack/bundled/test/test_logs_pack.yaml",
			"pack_name: test_logs_pack",
		} {
			if !strings.Contains(packShard, want) {
				t.Errorf("pack binding shard missing %q:\n%s", want, packShard)
			}
		}
		for _, forbid := range []string{"reducer_dir:", "symbol:"} {
			if strings.Contains(packShard, forbid) {
				t.Errorf("pack binding shard must not contain %q:\n%s", forbid, packShard)
			}
		}

		kindShard, ok := byPath["specs/generated/fact-kind-registry-contracts.d/kinds/test/resource.yaml"]
		if !ok {
			t.Fatalf("missing kind shard for test_resource")
		}
		if !strings.Contains(kindShard, "pack_bindings:\n    - pack/test_logs") {
			t.Errorf("kind shard missing pack_bindings entry:\n%s", kindShard)
		}
		reducerSection := kindShard
		if idx := strings.Index(kindShard, "pack_bindings:"); idx >= 0 {
			reducerSection = kindShard[:idx]
		}
		if strings.Contains(reducerSection, "pack/test_logs") {
			t.Errorf("kind shard mixed pack/test_logs into reducer_bindings:\n%s", kindShard)
		}

		retractGo, err := renderRetractablePackSurfacesGo(packs)
		if err != nil {
			t.Fatalf("renderRetractablePackSurfacesGo() error = %v", err)
		}
		if !strings.Contains(string(retractGo), `edgetype.EdgeType("LOGS_TO")`) {
			t.Fatalf("generated retractable pack surfaces missing LOGS_TO:\n%s", string(retractGo))
		}
	})

	t.Run("pack binding does not satisfy reducer consumption for unbound kind without disposition", func(t *testing.T) {
		t.Parallel()
		files := map[string]string{
			"go/internal/facts/cloud/fam.go": strings.ReplaceAll(fixtureFamily,
				`{Kind: "test_resource", PayloadSchemaDisposition: "pending_sdk_bump", PayloadSchemaReason: "fixture"},`,
				`{Kind: "test_resource", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/test_resource.v1.schema.json"},`),
			"go/internal/correlation/pack/bundled/test/test_logs_pack.yaml": fixturePackYAML,
		}
		root := writeFixtureTree(t, files)
		sdkDir := t.TempDir()
		if err := writeTestFile(t, filepath.Join(sdkDir, "schema", "test_resource.v1.schema.json"), `{"type":"object","properties":{"arn":{"type":"string"}}}`); err != nil {
			t.Fatal(err)
		}

		families, bindings, diags := discoverDeclarations(root, filepath.Join(root, "go"))
		_, packBindings := discoverAndValidatePacks(root, "", sdkDir, families, &diags)
		bindings = append(bindings, packBindings...)
		diags = append(diags, validateContracts(root, sdkDir, families, bindings)...)
		err := diags.err()
		if err == nil || !strings.Contains(err.Error(), "has no reducer binding and no no-reducer disposition") {
			t.Fatalf("error = %v, want missing reducer binding diagnostic for pack-only kind", err)
		}
	})

	t.Run("manifest-active pack binding satisfies reducer consumption and rejects stale disposition", func(t *testing.T) {
		t.Parallel()
		files := map[string]string{
			"go/internal/facts/cloud/fam.go": strings.ReplaceAll(fixtureFamily,
				`{Kind: "test_resource", PayloadSchemaDisposition: "pending_sdk_bump", PayloadSchemaReason: "fixture"},`,
				`{Kind: "test_resource", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/test_resource.v1.schema.json"},`),
			"go/internal/correlation/pack/bundled/test/test_logs_pack.yaml": fixturePackYAML,
			"go/internal/correlation/pack/bundled/manifest.yaml": `api_version: rule-pack-manifest/v1
packs:
  - file: test/test_logs_pack.yaml
    domain: test_materialization
`,
		}
		root := writeFixtureTree(t, files)
		sdkDir := t.TempDir()
		if err := writeTestFile(t, filepath.Join(sdkDir, "schema", "test_resource.v1.schema.json"), `{"type":"object","properties":{"arn":{"type":"string"}}}`); err != nil {
			t.Fatal(err)
		}

		families, bindings, diags := discoverDeclarations(root, filepath.Join(root, "go"))
		_, packBindings := discoverAndValidatePacks(root, "", sdkDir, families, &diags)
		bindings = append(bindings, packBindings...)
		diags = append(diags, validateContracts(root, sdkDir, families, bindings)...)
		if err := diags.err(); err != nil {
			t.Fatalf("manifest-active pack binding should satisfy reducer consumption, got:\n%v", err)
		}

		// Adding a stale no-reducer disposition on a manifest-active pack kind must fail closed.
		files["go/internal/facts/cloud/fam.go"] = strings.ReplaceAll(fixtureFamily,
			`{Kind: "test_resource", PayloadSchemaDisposition: "pending_sdk_bump", PayloadSchemaReason: "fixture"},`,
			`{Kind: "test_resource", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/test_resource.v1.schema.json", Disposition: "read_only", NoReducerReason: "stale", NoReducerEvidence: "none"},`)
		rootStale := writeFixtureTree(t, files)
		fStale, bStale, dStale := discoverDeclarations(rootStale, filepath.Join(rootStale, "go"))
		_, pbStale := discoverAndValidatePacks(rootStale, "", sdkDir, fStale, &dStale)
		bStale = append(bStale, pbStale...)
		dStale = append(dStale, validateContracts(rootStale, sdkDir, fStale, bStale)...)
		if err := dStale.err(); err == nil || !strings.Contains(err.Error(), "active correlation-pack reducer binding") {
			t.Fatalf("error = %v, want rejection for stale disposition on manifest-active pack kind", err)
		}
	})

	t.Run("pack consuming unconsumed kind fails closed in validateKindStates", func(t *testing.T) {
		t.Parallel()
		files := fixtureFiles()
		files["go/internal/facts/cloud/fam.go"] = strings.ReplaceAll(fixtureFamily,
			`{Kind: "test_warning", PayloadSchemaDisposition: "pending_sdk_bump", PayloadSchemaReason: "fixture", Disposition: "unconsumed",`,
			`{Kind: "test_warning", PayloadSchema: "github.com/eshu-hq/eshu-sdk/factschema/schema/test_warning.v1.schema.json", Disposition: "unconsumed",`)
		files["go/internal/correlation/pack/bundled/test/test_warning_pack.yaml"] = strings.ReplaceAll(fixturePackYAML,
			"fact_kind: test_resource", "fact_kind: test_warning")
		root := writeFixtureTree(t, files)
		sdkDir := t.TempDir()
		if err := writeTestFile(t, filepath.Join(sdkDir, "schema", "test_warning.v1.schema.json"), `{"type":"object","properties":{"arn":{"type":"string"}}}`); err != nil {
			t.Fatal(err)
		}

		families, bindings, diags := discoverDeclarations(root, filepath.Join(root, "go"))
		_, packBindings := discoverAndValidatePacks(root, "", sdkDir, families, &diags)
		bindings = append(bindings, packBindings...)
		diags = append(diags, validateContracts(root, sdkDir, families, bindings)...)
		err := diags.err()
		if err == nil || !strings.Contains(err.Error(), `cannot declare Disposition "unconsumed"`) {
			t.Fatalf("error = %v, want rejection when pack consumes unconsumed kind", err)
		}
	})

	t.Run("pack consuming read_only kind requires citing the pack in NoReducerReason", func(t *testing.T) {
		t.Parallel()
		files := fixtureFiles()
		files["go/internal/facts/cloud/fam.go"] = strings.ReplaceAll(fixtureFamily,
			"{Kind: \"test_warning\", PayloadSchemaDisposition: \"pending_sdk_bump\", PayloadSchemaReason: \"fixture\", Disposition: \"unconsumed\",\n\t\t\tNoReducerReason: \"warning only\",",
			"{Kind: \"test_warning\", PayloadSchema: \"github.com/eshu-hq/eshu-sdk/factschema/schema/test_warning.v1.schema.json\", Disposition: \"read_only\",\n\t\t\tNoReducerReason: \"read by API only\",")
		files["go/internal/correlation/pack/bundled/test/test_warning_pack.yaml"] = strings.ReplaceAll(fixturePackYAML,
			"fact_kind: test_resource", "fact_kind: test_warning")
		root := writeFixtureTree(t, files)
		sdkDir := t.TempDir()
		if err := writeTestFile(t, filepath.Join(sdkDir, "schema", "test_warning.v1.schema.json"), `{"type":"object","properties":{"arn":{"type":"string"}}}`); err != nil {
			t.Fatal(err)
		}

		families, bindings, diags := discoverDeclarations(root, filepath.Join(root, "go"))
		_, packBindings := discoverAndValidatePacks(root, "", sdkDir, families, &diags)
		bindings = append(bindings, packBindings...)
		diags = append(diags, validateContracts(root, sdkDir, families, bindings)...)
		err := diags.err()
		if err == nil || !strings.Contains(err.Error(), "without citing it in NoReducerReason") {
			t.Fatalf("error = %v, want missing pack citation diagnostic", err)
		}

		// Positive control: citing the pack name in NoReducerReason passes.
		files["go/internal/facts/cloud/fam.go"] = strings.ReplaceAll(fixtureFamily,
			"{Kind: \"test_warning\", PayloadSchemaDisposition: \"pending_sdk_bump\", PayloadSchemaReason: \"fixture\", Disposition: \"unconsumed\",\n\t\t\tNoReducerReason: \"warning only\",",
			"{Kind: \"test_warning\", PayloadSchema: \"github.com/eshu-hq/eshu-sdk/factschema/schema/test_warning.v1.schema.json\", Disposition: \"read_only\",\n\t\t\tNoReducerReason: \"read by API and correlation pack test_logs_pack\",")
		rootOK := writeFixtureTree(t, files)
		familiesOK, bindingsOK, diagsOK := discoverDeclarations(rootOK, filepath.Join(rootOK, "go"))
		_, packBindingsOK := discoverAndValidatePacks(rootOK, "", sdkDir, familiesOK, &diagsOK)
		bindingsOK = append(bindingsOK, packBindingsOK...)
		diagsOK = append(diagsOK, validateContracts(rootOK, sdkDir, familiesOK, bindingsOK)...)
		if err := diagsOK.err(); err != nil {
			t.Fatalf("read_only kind citing pack in NoReducerReason should pass, got:\n%v", err)
		}

		// Two packs consuming the same kind: citing only one pack (or a prefix) fails closed; citing both passes.
		filesTwo := fixtureFiles()
		packA := strings.ReplaceAll(strings.ReplaceAll(fixturePackYAML, "name: test_logs_pack", "name: alpha_pack"), "fact_kind: test_resource", "fact_kind: test_warning")
		packB := strings.ReplaceAll(strings.ReplaceAll(fixturePackYAML, "name: test_logs_pack", "name: beta_pack"), "fact_kind: test_resource", "fact_kind: test_warning")
		filesTwo["go/internal/correlation/pack/bundled/test/alpha_pack.yaml"] = packA
		filesTwo["go/internal/correlation/pack/bundled/test/beta_pack.yaml"] = packB
		filesTwo["go/internal/facts/cloud/fam.go"] = strings.ReplaceAll(fixtureFamily,
			"{Kind: \"test_warning\", PayloadSchemaDisposition: \"pending_sdk_bump\", PayloadSchemaReason: \"fixture\", Disposition: \"unconsumed\",\n\t\t\tNoReducerReason: \"warning only\",",
			"{Kind: \"test_warning\", PayloadSchema: \"github.com/eshu-hq/eshu-sdk/factschema/schema/test_warning.v1.schema.json\", Disposition: \"read_only\",\n\t\t\tNoReducerReason: \"read by API and correlation pack alpha_pack (not beta_pack_extra)\",")
		rootTwoFail := writeFixtureTree(t, filesTwo)
		fTwoFail, bTwoFail, dTwoFail := discoverDeclarations(rootTwoFail, filepath.Join(rootTwoFail, "go"))
		_, pbTwoFail := discoverAndValidatePacks(rootTwoFail, "", sdkDir, fTwoFail, &dTwoFail)
		bTwoFail = append(bTwoFail, pbTwoFail...)
		dTwoFail = append(dTwoFail, validateContracts(rootTwoFail, sdkDir, fTwoFail, bTwoFail)...)
		if err := dTwoFail.err(); err == nil || !strings.Contains(err.Error(), "pack/beta") {
			t.Fatalf("error = %v, want missing citation diagnostic for pack/beta (substring beta_pack_extra must not match)", err)
		}

		filesTwo["go/internal/facts/cloud/fam.go"] = strings.ReplaceAll(fixtureFamily,
			"{Kind: \"test_warning\", PayloadSchemaDisposition: \"pending_sdk_bump\", PayloadSchemaReason: \"fixture\", Disposition: \"unconsumed\",\n\t\t\tNoReducerReason: \"warning only\",",
			"{Kind: \"test_warning\", PayloadSchema: \"github.com/eshu-hq/eshu-sdk/factschema/schema/test_warning.v1.schema.json\", Disposition: \"read_only\",\n\t\t\tNoReducerReason: \"read by API and correlation packs pack/alpha, beta_pack\",")
		rootTwoOK := writeFixtureTree(t, filesTwo)
		fTwoOK, bTwoOK, dTwoOK := discoverDeclarations(rootTwoOK, filepath.Join(rootTwoOK, "go"))
		_, pbTwoOK := discoverAndValidatePacks(rootTwoOK, "", sdkDir, fTwoOK, &dTwoOK)
		bTwoOK = append(bTwoOK, pbTwoOK...)
		dTwoOK = append(dTwoOK, validateContracts(rootTwoOK, sdkDir, fTwoOK, bTwoOK)...)
		if err := dTwoOK.err(); err != nil {
			t.Fatalf("two packs both cited in NoReducerReason should pass, got:\n%v", err)
		}
	})

	t.Run("pack with unknown fact_kind fails closed", func(t *testing.T) {
		t.Parallel()
		files := fixtureFiles()
		files["go/internal/correlation/pack/bundled/test/bad.yaml"] = strings.ReplaceAll(fixturePackYAML, "fact_kind: test_resource", "fact_kind: unknown_wire_kind")
		root := writeFixtureTree(t, files)

		families, _, diags := discoverDeclarations(root, filepath.Join(root, "go"))
		discoverAndValidatePacks(root, "", "", families, &diags)
		err := diags.err()
		if err == nil || !strings.Contains(err.Error(), "unknown_wire_kind") {
			t.Fatalf("error = %v, want unknown_wire_kind diagnostic", err)
		}
	})

	t.Run("pack with incompatible schema_version fails closed", func(t *testing.T) {
		t.Parallel()
		files := fixtureFiles()
		files["go/internal/correlation/pack/bundled/test/bad.yaml"] = strings.ReplaceAll(fixturePackYAML, "schema_version: 1.0.0", "schema_version: 2.0.0")
		root := writeFixtureTree(t, files)

		families, _, diags := discoverDeclarations(root, filepath.Join(root, "go"))
		discoverAndValidatePacks(root, "", "", families, &diags)
		err := diags.err()
		if err == nil || !strings.Contains(err.Error(), "incompatible major") {
			t.Fatalf("error = %v, want incompatible major diagnostic", err)
		}
	})

	t.Run("stale pending_sdk_bump disposition fails closed when schema file exists", func(t *testing.T) {
		t.Parallel()
		root := writeFixtureTree(t, fixtureFiles())
		sdkDir := t.TempDir()
		if err := writeTestFile(t, filepath.Join(sdkDir, "schema", "test_resource.v1.schema.json"), `{"type":"object"}`); err != nil {
			t.Fatal(err)
		}
		families, bindings, diags := discoverDeclarations(root, filepath.Join(root, "go"))
		diags = append(diags, validateContracts(root, sdkDir, families, bindings)...)
		err := diags.err()
		if err == nil || !strings.Contains(err.Error(), "stale PayloadSchemaDisposition") {
			t.Fatalf("error = %v, want stale PayloadSchemaDisposition diagnostic", err)
		}
	})

	t.Run("renderRetractablePackSurfacesGo handles empty and populated node+edge sets", func(t *testing.T) {
		t.Parallel()
		emptyGo, err := renderRetractablePackSurfacesGo(nil)
		if err != nil {
			t.Fatalf("renderRetractablePackSurfacesGo(nil) error = %v", err)
		}
		if !strings.Contains(string(emptyGo), "correlationPackRetractNodeLabels") {
			t.Fatalf("empty output missing var declaration:\n%s", string(emptyGo))
		}
		populatedGo, err := renderRetractablePackSurfacesGo([]packcontract.DiscoveredPack{{
			RelPath: "packs/demo.yaml",
			Pack: pack.Pack{
				Outputs: []pack.Output{
					{Name: "n", Kind: pack.OutputNode, Label: "ExternalPrincipal"},
					{Name: "e", Kind: pack.OutputEdge, Label: "GRANTS_ACCESS_TO"},
				},
			},
		}})
		if err != nil {
			t.Fatalf("renderRetractablePackSurfacesGo(populated) error = %v", err)
		}
		got := string(populatedGo)
		if !strings.Contains(got, `"ExternalPrincipal"`) || !strings.Contains(got, `edgetype.EdgeType("GRANTS_ACCESS_TO")`) {
			t.Fatalf("populated output missing node/edge surfaces:\n%s", got)
		}
		_ = os.ErrNotExist
	})
}
