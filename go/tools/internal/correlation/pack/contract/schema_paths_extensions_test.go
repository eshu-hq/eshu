// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestValidatePackPayloadPathsSupportsAdditionalPropertiesTrueAndNewConstructs(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	openSchema := `{
		"type": "object",
		"additionalProperties": true,
		"properties": {
			"account_id": {"type": "string"},
			"resource_id": {"type": "string"},
			"resource_type": {"type": "string"}
		}
	}`
	closedSchema := `{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"account_id": {"type": "string"},
			"items": {"type": "array", "items": {"type": "object", "properties": {"id": {"type": "string"}}}}
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "open.v1.schema.json"), []byte(openSchema), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "closed.v1.schema.json"), []byte(closedSchema), 0o600); err != nil {
		t.Fatal(err)
	}

	raw := `
api_version: correlation-pack/v1
metadata: {name: path_ext, version: 1.0.0, domain: path_ext_domain}
limits: {max_rules: 16, max_matches: 4, max_for_each: 16, max_intents: 100, max_expression_depth: 6, max_input_facts: 100}
inputs:
  - {name: closed, fact_kind: closed_kind}
  - {name: open, fact_kind: open_kind}
indexes:
  - {name: open_idx, rules: [idx-open-id, idx-open-attr]}
rules:
  - name: extract-closed
    kind: extract_key
    input: closed
    when: {op: not, of: [{op: list_empty, over: fact.attributes.items}]}
    key: {concat: [{ref: fact.attributes.account_id}, {literal: "|x"}]}
  - name: extract-items
    kind: extract_key
    input: closed
    for_each: {path: fact.attributes.items, as: item, max: 8}
    key: {ref: item.id}
  - name: idx-open-id
    kind: extract_key
    input: open
    key: {ref: fact.attributes.resource_id}
  - name: idx-open-attr
    kind: extract_key
    input: open
    key: {ref: fact.attributes.attributes.nested_key}
  - name: match-items
    kind: match
    left: extract-items
    max_matches: 2
    joins:
      - {as: res, key: {ref: key}, index: open_idx, max_matches: 2, optional: true}
  - name: rollup-closed
    kind: rollup
    left: extract-closed
    items: match-items
    dedup_key: {ref: key}
    classes:
      - {name: ok, when: {op: exists, left: {ref: res.attributes.attributes.deep_field}}}
    collect:
      ids: {class: ok, expr: {ref: res.attributes.resource_id}}
  - name: admit-closed
    kind: admit
    match: rollup-closed
    when: {op: exists, left: {ref: rollup.total}}
    confidence: 0.95
    min_confidence: 0.9
  - name: derive-closed
    kind: derive
    from: admit-closed
    emit: [props]
outputs:
  - name: props
    kind: node_properties
    label: CloudResource
    id:
      stable_id:
        namespace: CloudResource
        fields:
          account_id: {ref: left.attributes.account_id}
    properties:
      total: {ref: rollup.total}
    optional_properties:
      ids: {ref: rollup.values.ids}
retraction:
  key: {ref: left.id}
`
	p, err := pack.Decode([]byte(raw))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	fks := map[string]FactKindInfo{
		"open_kind":   {Kind: "open_kind", TruthProfile: facts.FactKindTruthDeterministic, PayloadSchema: "open.v1.schema.json"},
		"closed_kind": {Kind: "closed_kind", TruthProfile: facts.FactKindTruthDeterministic, PayloadSchema: "closed.v1.schema.json"},
	}
	violations, err := ValidatePacks([]DiscoveredPack{{RelPath: "test.yaml", Pack: p}}, ValidateOptions{
		FactKinds: fks,
		SchemaDir: dir,
	})
	if err != nil {
		t.Fatalf("ValidatePacks: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("unexpected violations: %v", violations)
	}

	// Verify closed schema still rejects undeclared fields inside optional_properties.
	p.Outputs[0].OptionalProperties["bad"] = pack.Expr{Ref: "left.attributes.does_not_exist"}
	violations, err = ValidatePacks([]DiscoveredPack{{RelPath: "test.yaml", Pack: p}}, ValidateOptions{
		FactKinds: fks,
		SchemaDir: dir,
	})
	if err != nil {
		t.Fatalf("ValidatePacks: %v", err)
	}
	if len(violations) != 1 || violations[0].Kind != "undeclared_payload_field" {
		t.Fatalf("violations = %v, want 1 undeclared_payload_field", violations)
	}
}

func TestValidatePackPayloadPathsRejectsTopLevelTypoOnAdditionalPropertiesTrueSchema(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	openSchema := `{
		"type": "object",
		"additionalProperties": true,
		"properties": {
			"account_id": {"type": "string"},
			"resource_id": {"type": "string"},
			"resource_type": {"type": "string"}
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "aws_resource.v1.schema.json"), []byte(openSchema), 0o600); err != nil {
		t.Fatal(err)
	}
	fks := map[string]FactKindInfo{
		"aws_resource": {
			Kind:          "aws_resource",
			TruthProfile:  facts.FactKindTruthDeterministic,
			PayloadSchema: "aws_resource.v1.schema.json",
		},
	}

	buildPack := func(t *testing.T, keyRef string) pack.Pack {
		t.Helper()
		raw := `
api_version: correlation-pack/v1
metadata: {name: typo_guard, version: 1.0.0, domain: typo_guard_domain}
limits: {max_rules: 8, max_matches: 2, max_for_each: 8, max_intents: 100, max_expression_depth: 6, max_input_facts: 100}
inputs:
  - {name: resources, fact_kind: aws_resource}
indexes:
  - {name: res_idx, rule: idx-res}
rules:
  - name: extract-left
    kind: extract_key
    input: resources
    key: {ref: ` + keyRef + `}
  - name: idx-res
    kind: extract_key
    input: resources
    key: {ref: fact.attributes.resource_id}
  - name: match-res
    kind: match
    left: extract-left
    index: res_idx
    max_matches: 2
  - name: admit-res
    kind: admit
    match: match-res
    when: {op: exists, left: {ref: right.attributes.resource_id}}
    confidence: 0.95
    min_confidence: 0.9
  - name: derive-res
    kind: derive
    from: admit-res
    emit: [edge-out]
outputs:
  - name: edge-out
    kind: edge
    label: LOGS_TO
    from: {ref: left.attributes.resource_id}
    to: {ref: right.attributes.resource_id}
    truth_level: derived
retraction:
  key: {ref: left.id}
`
		p, err := pack.Decode([]byte(raw))
		if err != nil {
			t.Fatalf("Decode(%s): %v", keyRef, err)
		}
		return p
	}

	// Positive: nested scanner bag under attributes.<subkey> is permitted on additionalProperties: true.
	okViolations, err := ValidatePacks(
		[]DiscoveredPack{{RelPath: "ok.yaml", Pack: buildPack(t, "fact.attributes.attributes.s3_bucket_name")}},
		ValidateOptions{FactKinds: fks, SchemaDir: dir},
	)
	if err != nil {
		t.Fatalf("ValidatePacks(valid nested bag): %v", err)
	}
	if len(okViolations) != 0 {
		t.Fatalf("valid nested attributes.<subkey> produced violations: %v", okViolations)
	}

	// Negative: top-level typo on additionalProperties: true schema must fail closed.
	for _, badRef := range []string{
		"fact.attributes.logging_target_bucket_typo",
		"fact.attributes.attributes",
	} {
		t.Run(badRef, func(t *testing.T) {
			t.Parallel()
			violations, err := ValidatePacks(
				[]DiscoveredPack{{RelPath: "typo.yaml", Pack: buildPack(t, badRef)}},
				ValidateOptions{FactKinds: fks, SchemaDir: dir},
			)
			if err != nil {
				t.Fatalf("ValidatePacks(%s): %v", badRef, err)
			}
			if len(violations) != 1 || violations[0].Kind != "undeclared_payload_field" {
				t.Fatalf("ValidatePacks(%s) violations = %v, want 1 undeclared_payload_field", badRef, violations)
			}
		})
	}
}

func TestValidatePackPayloadPathsValidatesFromKeysAndToKeys(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	schema := `{
		"type": "object",
		"additionalProperties": false,
		"properties": {
			"repo_id": {"type": "string"},
			"relative_path": {"type": "string"}
		}
	}`
	if err := os.WriteFile(filepath.Join(dir, "decl.v1.schema.json"), []byte(schema), 0o600); err != nil {
		t.Fatal(err)
	}
	fks := map[string]FactKindInfo{
		"decl_kind": {Kind: "decl_kind", TruthProfile: facts.FactKindTruthDeterministic, PayloadSchema: "decl.v1.schema.json"},
	}

	buildPack := func(t *testing.T, fromField, toField string) pack.Pack {
		t.Helper()
		raw := `
api_version: correlation-pack/v1
metadata: {name: composite_keys_test, version: 1.0.0, domain: composite_keys_domain}
limits: {max_rules: 8, max_matches: 2, max_for_each: 8, max_intents: 100, max_expression_depth: 6, max_input_facts: 100}
inputs:
  - {name: decls, fact_kind: decl_kind}
indexes:
  - {name: decl_idx, rule: extract-decl}
rules:
  - name: extract-decl
    kind: extract_key
    input: decls
    key: {ref: fact.attributes.repo_id}
  - name: match-decl
    kind: match
    left: extract-decl
    index: decl_idx
    max_matches: 2
  - name: admit-decl
    kind: admit
    match: match-decl
    when: {op: exists, left: {ref: left.attributes.repo_id}}
    confidence: 0.95
    min_confidence: 0.9
  - name: derive-decl
    kind: derive
    from: admit-decl
    emit: [edge-out]
outputs:
  - name: edge-out
    kind: edge
    label: DECLARES_RUNTIME
    from_keys:
      id: {ref: left.attributes.` + fromField + `}
    to_keys:
      repo_id: {ref: left.attributes.repo_id}
      relative_path: {ref: left.attributes.` + toField + `}
    truth_level: derived
retraction:
  key: {ref: left.id}
`
		p, err := pack.Decode([]byte(raw))
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		return p
	}

	if v, err := ValidatePacks([]DiscoveredPack{{RelPath: "ok.yaml", Pack: buildPack(t, "repo_id", "relative_path")}}, ValidateOptions{FactKinds: fks, SchemaDir: dir}); err != nil || len(v) != 0 {
		t.Fatalf("valid from_keys/to_keys violations=%v err=%v, want none", v, err)
	}
	if v, err := ValidatePacks([]DiscoveredPack{{RelPath: "bad_from.yaml", Pack: buildPack(t, "missing_from", "relative_path")}}, ValidateOptions{FactKinds: fks, SchemaDir: dir}); err != nil || len(v) != 1 || v[0].Kind != "undeclared_payload_field" {
		t.Fatalf("bad from_keys violations=%v err=%v, want 1 undeclared_payload_field", v, err)
	}
	if v, err := ValidatePacks([]DiscoveredPack{{RelPath: "bad_to.yaml", Pack: buildPack(t, "repo_id", "missing_to")}}, ValidateOptions{FactKinds: fks, SchemaDir: dir}); err != nil || len(v) != 1 || v[0].Kind != "undeclared_payload_field" {
		t.Fatalf("bad to_keys violations=%v err=%v, want 1 undeclared_payload_field", v, err)
	}
}
