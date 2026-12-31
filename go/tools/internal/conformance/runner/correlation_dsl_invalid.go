// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

// syntheticInvalidCorrelationPacks returns in-memory fail-closed probes used
// when an external -pack run does not declare its own invalid_packs. They
// exercise the same Decode rejections as the bundled invalid corpus without
// requiring a repository checkout.
func syntheticInvalidCorrelationPacks() [][]byte {
	return [][]byte{
		[]byte(`api_version: correlation-pack/v1
metadata:
  name: missing_limits
  version: 1.0.0
  domain: aws_resource_relationship
inputs:
  - name: instances
    fact_kind: aws_ec2_instance
rules:
  - name: extract-instance-id
    kind: extract_key
    input: instances
    key: {ref: fact.attributes.arn}
retraction:
  key:
    stable_id:
      namespace: missing_limits
      parts: [{ref: left.id}]
`),
		[]byte(`api_version: correlation-pack/v1
metadata:
  name: unbounded_max_rules
  version: 1.0.0
  domain: aws_resource_relationship
limits:
  max_rules: 65
  max_matches: 4
  max_for_each: 16
  max_intents: 1000
  max_expression_depth: 6
  max_input_facts: 10000
inputs:
  - name: instances
    fact_kind: aws_ec2_instance
rules:
  - name: extract-instance-id
    kind: extract_key
    input: instances
    key: {ref: fact.attributes.arn}
  - name: match-instance-itself
    kind: match
    left: extract-instance-id
    max_matches: 1
  - name: admit-instance
    kind: admit
    match: match-instance-itself
    when:
      op: exists
      left: {ref: left.attributes.arn}
    confidence: 0.95
    min_confidence: 0.9
retraction:
  key:
    stable_id:
      namespace: unbounded_max_rules
      parts: [{ref: left.id}]
`),
		[]byte(`api_version: correlation-pack/v1
metadata:
  name: unknown_field
  version: 1.0.0
  domain: aws_resource_relationship
extra_unbounded: true
limits:
  max_rules: 16
  max_matches: 4
  max_for_each: 16
  max_intents: 1000
  max_expression_depth: 6
  max_input_facts: 10000
inputs:
  - name: instances
    fact_kind: aws_ec2_instance
rules:
  - name: extract-instance-id
    kind: extract_key
    input: instances
    key: {ref: fact.attributes.arn}
retraction:
  key:
    stable_id:
      namespace: unknown_field
      parts: [{ref: left.id}]
`),
		[]byte(`api_version: correlation-pack/v1
metadata:
  name: truth_ceiling_exact
  version: 1.0.0
  domain: aws_resource_relationship
truth_ceiling: exact
limits:
  max_rules: 16
  max_matches: 4
  max_for_each: 16
  max_intents: 1000
  max_expression_depth: 6
  max_input_facts: 10000
inputs:
  - name: instances
    fact_kind: aws_ec2_instance
rules:
  - name: extract-instance-id
    kind: extract_key
    input: instances
    key: {ref: fact.attributes.arn}
  - name: match-instance-itself
    kind: match
    left: extract-instance-id
    max_matches: 1
  - name: admit-instance
    kind: admit
    match: match-instance-itself
    when:
      op: exists
      left: {ref: left.attributes.arn}
    confidence: 0.95
    min_confidence: 0.9
retraction:
  key:
    stable_id:
      namespace: truth_ceiling_exact
      parts: [{ref: left.id}]
`),
	}
}
