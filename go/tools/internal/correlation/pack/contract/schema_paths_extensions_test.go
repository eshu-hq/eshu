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
