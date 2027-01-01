// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

const validExtensionsPackYAML = `
api_version: correlation-pack/v1
metadata:
  name: ext_test
  version: 1.0.0
  domain: ext_domain
limits:
  max_rules: 32
  max_matches: 4
  max_for_each: 16
  max_intents: 100
  max_expression_depth: 6
  max_input_facts: 1000
inputs:
  - name: subjects
    fact_kind: subject_fact
  - name: targets
    fact_kind: target_fact
indexes:
  - name: targets_multi
    rules: [extract-target-a, extract-target-b]
    conflict_policy: mark_ambiguous
rules:
  - name: extract-subject
    kind: extract_key
    input: subjects
    when:
      op: not
      of: [{op: list_empty, over: fact.attributes.items}]
    key:
      concat:
        - {ref: fact.attributes.account}
        - {literal: "|"}
        - {ref: fact.attributes.name, normalize: [{op: strip_suffix, arg: ":*"}]}
  - name: extract-items
    kind: extract_key
    input: subjects
    for_each: {path: fact.attributes.items, as: item, max: 8}
    key: {ref: item.id}
  - name: extract-target-a
    kind: extract_key
    input: targets
    key: {ref: fact.attributes.id}
  - name: extract-target-b
    kind: extract_key
    input: targets
    key: {ref: fact.attributes.arn}
  - name: match-items
    kind: match
    left: extract-items
    max_matches: 4
    joins:
      - as: target
        key: {ref: key}
        index: targets_multi
        max_matches: 4
        optional: true
  - name: rollup-subject
    kind: rollup
    left: extract-subject
    items: match-items
    dedup_key: {ref: key}
    default_class: unresolved
    default_reason: fallback_reason
    classes:
      - name: ok
        when: {op: equals, left: {ref: join_status.target}, right: {literal: matched}}
      - name: unresolved
        reason: missing_target
        when: {op: not_equals, left: {ref: join_status.target}, right: {literal: matched}}
    collect:
      ids: {class: ok, expr: {ref: key}}
  - name: admit-rollup
    kind: admit
    match: rollup-subject
    when: {op: exists, left: {ref: rollup.total}}
    confidence: 0.95
    min_confidence: 0.9
  - name: derive-rollup
    kind: derive
    from: admit-rollup
    emit: [node-props]
outputs:
  - name: node-props
    kind: node_properties
    label: CloudResource
    id:
      stable_id:
        namespace: CloudResource
        fields:
          account_id: {ref: left.attributes.account}
          resource_id: {ref: left.attributes.name}
    properties:
      total: {ref: rollup.total}
    optional_properties:
      ids: {ref: rollup.values.ids}
retraction:
  key:
    stable_id:
      namespace: ext
      parts: [{ref: left.id}]
`

func TestExtensionsPackValidAndConformsToSchema(t *testing.T) {
	t.Parallel()

	p, err := pack.Decode([]byte(validExtensionsPackYAML))
	if err != nil {
		t.Fatalf("Decode valid extensions pack: %v", err)
	}
	encoded, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		t.Fatal(err)
	}
	if err := validateSchema(loadSchema(t), loadSchema(t), doc, "$"); err != nil {
		t.Fatalf("extensions pack fails JSON Schema: %v", err)
	}
}

func TestExtensionsValidationRejectsInvalidForms(t *testing.T) {
	t.Parallel()

	base, err := pack.Decode([]byte(validExtensionsPackYAML))
	if err != nil {
		t.Fatal(err)
	}
	clone := func(fn func(*pack.Pack)) pack.Pack {
		raw, _ := json.Marshal(base)
		var p pack.Pack
		_ = json.Unmarshal(raw, &p)
		fn(&p)
		return p
	}
	cases := map[string]pack.Pack{
		"stable_id both parts and fields": clone(func(p *pack.Pack) {
			p.Outputs[0].ID.StableID.Parts = []pack.Expr{{Ref: "left.id"}}
		}),
		"stable_id neither parts nor fields": clone(func(p *pack.Pack) {
			p.Outputs[0].ID.StableID.Fields = nil
		}),
		"stable_id invalid field name": clone(func(p *pack.Pack) {
			p.Outputs[0].ID.StableID.Fields["BAD NAME"] = pack.Expr{Ref: "left.id"}
		}),
		"stable_id too many fields": clone(func(p *pack.Pack) {
			m := make(map[string]pack.Expr, pack.HardMaxFanIn+1)
			for i := 0; i <= pack.HardMaxFanIn; i++ {
				m["f"+strings.Repeat("a", i+1)] = pack.Expr{Ref: "left.id"}
			}
			p.Outputs[0].ID.StableID.Fields = m
		}),
		"concat too many parts": clone(func(p *pack.Pack) {
			parts := make([]pack.Expr, pack.HardMaxFanIn+1)
			for i := range parts {
				parts[i] = pack.Expr{Ref: "fact.id"}
			}
			p.Rules[0].Key.Concat = parts
		}),
		"strip_suffix missing arg": clone(func(p *pack.Pack) {
			p.Rules[0].Key.Concat[2].Normalize = []pack.Normalizer{{Op: pack.NormStripSuffix}}
		}),
		"list_empty missing over": clone(func(p *pack.Pack) {
			p.Rules[0].When = &pack.Predicate{Op: pack.PredListEmpty}
		}),
		"list_empty stray left": clone(func(p *pack.Pack) {
			p.Rules[0].When = &pack.Predicate{Op: pack.PredListEmpty, Over: "fact.attributes.items", Left: &pack.Expr{Ref: "fact.id"}}
		}),
		"index both rule and rules": clone(func(p *pack.Pack) {
			p.Indexes[0].Rule = "extract-target-a"
		}),
		"index neither rule nor rules": clone(func(p *pack.Pack) {
			p.Indexes[0].Rules = nil
		}),
		"index duplicate rule in rules": clone(func(p *pack.Pack) {
			p.Indexes[0].Rules = []string{"extract-target-a", "extract-target-a"}
		}),
		"index mixed input scopes": clone(func(p *pack.Pack) {
			p.Inputs = append(p.Inputs, pack.Input{Name: "cross", FactKind: "target_fact", Scope: pack.ScopeCross})
			p.Rules[3].Input = "cross"
		}),
		"join reserved alias": clone(func(p *pack.Pack) {
			p.Rules[4].Joins[0].As = "rollup"
		}),
		"join duplicate alias": clone(func(p *pack.Pack) {
			j := p.Rules[4].Joins[0]
			p.Rules[4].Joins = append(p.Rules[4].Joins, j)
		}),
		"join unknown index": clone(func(p *pack.Pack) {
			p.Rules[4].Joins[0].Index = "nope"
		}),
		"join nil key": clone(func(p *pack.Pack) {
			p.Rules[4].Joins[0].Key = nil
		}),
		"join invalid max_matches": clone(func(p *pack.Pack) {
			p.Rules[4].Joins[0].MaxMatches = ptr(0)
		}),
		"rollup unknown items": clone(func(p *pack.Pack) {
			p.Rules[5].Items = "extract-items"
		}),
		"rollup empty classes": clone(func(p *pack.Pack) {
			p.Rules[5].Classes = nil
		}),
		"rollup class nil when": clone(func(p *pack.Pack) {
			p.Rules[5].Classes[0].When = nil
		}),
		"rollup collect unknown class": clone(func(p *pack.Pack) {
			p.Rules[5].Collect["ids"] = pack.RollupCollect{Class: "missing", Expr: &pack.Expr{Ref: "key"}}
		}),
		"rollup collect nil expr": clone(func(p *pack.Pack) {
			p.Rules[5].Collect["ids"] = pack.RollupCollect{Class: "ok"}
		}),
		"optional property duplicates required": clone(func(p *pack.Pack) {
			p.Outputs[0].OptionalProperties["total"] = pack.Expr{Ref: "rollup.total"}
		}),
		"retraction key references rollup": clone(func(p *pack.Pack) {
			p.Retraction.Key = &pack.Expr{Ref: "rollup.total"}
		}),
		"join_list with ref": clone(func(p *pack.Pack) {
			p.Rules[0].Key = &pack.Expr{Ref: "fact.attributes.account", JoinList: "fact.attributes.items"}
		}),
		"unknown cidr_canonical args": clone(func(p *pack.Pack) {
			p.Rules[0].Key = &pack.Expr{Ref: "fact.attributes.account", Normalize: []pack.Normalizer{{Op: pack.NormCIDRCanonical, Arg: "nope"}}}
		}),
		"rollup collect unknown mode": clone(func(p *pack.Pack) {
			p.Rules[5].Collect["ids"] = pack.RollupCollect{Mode: "sum_int", Expr: &pack.Expr{Ref: "key"}}
		}),
		"group_by_key on non-rollup": clone(func(p *pack.Pack) {
			p.Rules[4].GroupByKey = true
		}),
		"edge_identity_keys on non-edge": clone(func(p *pack.Pack) {
			p.Outputs[0].EdgeIdentityKeys = []string{"total"}
		}),
		"from_keys on non-edge": clone(func(p *pack.Pack) {
			p.Outputs[0].FromKeys = map[string]pack.Expr{"id": {Ref: "left.id"}}
		}),
		"to_keys on non-edge": clone(func(p *pack.Pack) {
			p.Outputs[0].ToKeys = map[string]pack.Expr{"id": {Ref: "left.id"}}
		}),
	}
	for name, p := range cases {
		if err := p.Validate(); !errors.Is(err, pack.ErrInvalid) {
			t.Errorf("%s: Validate() = %v, want ErrInvalid", name, err)
		}
	}
}

func TestEdgeCompositeKeysAndEdgeIdentityKeysValidation(t *testing.T) {
	t.Parallel()

	const validYAML = `
api_version: correlation-pack/v1
metadata:
  name: composite_edge_ext
  version: 1.0.0
  domain: composite_edge_ext
limits:
  max_rules: 8
  max_matches: 4
  max_for_each: 16
  max_intents: 100
  max_expression_depth: 6
  max_input_facts: 100
inputs:
  - name: decls
    fact_kind: runtime_declaration.version
rules:
  - name: extract-decl
    kind: extract_key
    input: decls
    key: {ref: fact.id}
  - name: match-decl
    kind: match
    left: extract-decl
    max_matches: 1
  - name: admit-decl
    kind: admit
    match: match-decl
    when: {op: exists, left: {ref: left.attributes.repo_id}}
    confidence: 0.95
    min_confidence: 0.9
  - name: derive-decl
    kind: derive
    from: admit-decl
    emit: [decl-edge]
outputs:
  - name: decl-edge
    kind: edge
    label: DECLARES_RUNTIME
    from: {ref: left.attributes.repo_id}
    to_keys:
      repo_id: {ref: left.attributes.repo_id}
      relative_path: {ref: left.attributes.relative_path}
    edge_identity_keys: [pattern]
    properties:
      pattern: {ref: left.attributes.pattern}
retraction:
  key: {ref: left.id}
`
	base, err := pack.Decode([]byte(validYAML))
	if err != nil {
		t.Fatalf("Decode(validYAML): %v", err)
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("Validate(validYAML): %v", err)
	}

	clone := func(fn func(*pack.Pack)) pack.Pack {
		cp, err := pack.Decode([]byte(validYAML))
		if err != nil {
			t.Fatal(err)
		}
		fn(&cp)
		return cp
	}
	bad := map[string]pack.Pack{
		"both to and to_keys": clone(func(p *pack.Pack) {
			p.Outputs[0].To = &pack.Expr{Ref: "left.id"}
		}),
		"neither to nor to_keys": clone(func(p *pack.Pack) {
			p.Outputs[0].ToKeys = nil
		}),
		"both from and from_keys": clone(func(p *pack.Pack) {
			p.Outputs[0].FromKeys = map[string]pack.Expr{"id": {Ref: "left.attributes.repo_id"}}
		}),
		"edge_identity_key missing from properties": clone(func(p *pack.Pack) {
			p.Outputs[0].EdgeIdentityKeys = []string{"undeclared"}
		}),
		"duplicate edge_identity_key": clone(func(p *pack.Pack) {
			p.Outputs[0].EdgeIdentityKeys = []string{"pattern", "pattern"}
		}),
	}
	for name, p := range bad {
		if err := p.Validate(); !errors.Is(err, pack.ErrInvalid) {
			t.Errorf("%s: Validate() = %v, want ErrInvalid", name, err)
		}
	}
}

func TestSDKWrapperHelpersAndDigestPrefix(t *testing.T) {
	t.Parallel()

	p, err := pack.Decode([]byte(validExtensionsPackYAML))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	digest, err := p.Digest()
	if err != nil {
		t.Fatalf("Digest: %v", err)
	}
	if !strings.HasPrefix(digest, pack.DigestPrefix) {
		t.Fatalf("Digest() = %q, want prefix %q", digest, pack.DigestPrefix)
	}
	if got := pack.WeakerOf(pack.TruthLevelExact, pack.TruthLevelPartial); got != pack.TruthLevelPartial {
		t.Fatalf("WeakerOf(exact, partial) = %q, want partial", got)
	}
}
