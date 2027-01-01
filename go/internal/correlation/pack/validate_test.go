// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	sdkpack "github.com/eshu-hq/eshu-sdk/rulepack"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

func str(s string) *string { return &s }

func ptr[T any](v T) *T { return &v }

func ruleIdx(t *testing.T, p pack.Pack, name string) int {
	t.Helper()
	for i, r := range p.Rules {
		if r.Name == name {
			return i
		}
	}
	t.Fatalf("rule %q not found", name)
	return -1
}

func TestValidateRejectsContractViolations(t *testing.T) {
	t.Parallel()

	const admit = "admit-ec2-uses-profile"
	nested := func(depth int) pack.Expr {
		e := pack.Expr{Literal: str("leaf")}
		for i := 0; i < depth; i++ {
			e = pack.Expr{Coalesce: []pack.Expr{e}}
		}
		return e
	}
	tests := []struct {
		name   string
		mutate func(t *testing.T, p *pack.Pack)
		want   string
	}{
		{"NaN confidence", func(t *testing.T, p *pack.Pack) { p.Rules[ruleIdx(t, *p, admit)].Confidence = ptr(math.NaN()) }, "confidence"},
		{"Inf confidence", func(t *testing.T, p *pack.Pack) { p.Rules[ruleIdx(t, *p, admit)].Confidence = ptr(math.Inf(1)) }, "confidence"},
		{"NaN min confidence", func(t *testing.T, p *pack.Pack) { p.Rules[ruleIdx(t, *p, admit)].MinConfidence = ptr(math.NaN()) }, "min_confidence"},
		{"-Inf min confidence", func(t *testing.T, p *pack.Pack) { p.Rules[ruleIdx(t, *p, admit)].MinConfidence = ptr(math.Inf(-1)) }, "min_confidence"},
		{"confidence above 1", func(t *testing.T, p *pack.Pack) { p.Rules[ruleIdx(t, *p, admit)].Confidence = ptr(1.01) }, "confidence"},
		{"NaN provisional", func(t *testing.T, p *pack.Pack) {
			nan := math.NaN()
			p.Rules[ruleIdx(t, *p, admit)].ProvisionalMinConfidence = &nan
		}, "provisional_min_confidence"},
		{"provisional not below min", func(t *testing.T, p *pack.Pack) {
			v := 0.95
			p.Rules[ruleIdx(t, *p, admit)].ProvisionalMinConfidence = &v
		}, "provisional_min_confidence"},
		{"admit without confidence", func(t *testing.T, p *pack.Pack) { p.Rules[ruleIdx(t, *p, admit)].Confidence = nil }, "confidence is required"},
		{"admit without min_confidence", func(t *testing.T, p *pack.Pack) { p.Rules[ruleIdx(t, *p, admit)].MinConfidence = nil }, "min_confidence is required"},
		{"match with omitted max_matches", func(t *testing.T, p *pack.Pack) {
			p.Rules[ruleIdx(t, *p, "match-instance-to-profile")].MaxMatches = nil
		}, "max_matches is required"},
		{"extract_key with stray zero confidence", func(t *testing.T, p *pack.Pack) { p.Rules[0].Confidence = ptr(0.0) }, "must not set confidence"},
		{"extract_key with stray zero min_confidence", func(t *testing.T, p *pack.Pack) { p.Rules[0].MinConfidence = ptr(0.0) }, "must not set min_confidence"},
		{"extract_key with stray zero max_matches", func(t *testing.T, p *pack.Pack) { p.Rules[0].MaxMatches = ptr(0) }, "must not set max_matches"},
		{"match with stray zero confidence", func(t *testing.T, p *pack.Pack) {
			p.Rules[ruleIdx(t, *p, "match-instance-to-profile")].Confidence = ptr(0.0)
		}, "must not set confidence"},
		{"admit with stray zero max_matches", func(t *testing.T, p *pack.Pack) { p.Rules[ruleIdx(t, *p, admit)].MaxMatches = ptr(0) }, "must not set max_matches"},
		{"match without max_matches", func(t *testing.T, p *pack.Pack) {
			p.Rules[ruleIdx(t, *p, "match-instance-to-profile")].MaxMatches = ptr(0)
		}, "max_matches"},
		{"match max_matches negative", func(t *testing.T, p *pack.Pack) {
			p.Rules[ruleIdx(t, *p, "match-instance-to-profile")].MaxMatches = ptr(-1)
		}, "max_matches"},
		{"match max_matches above pack limit", func(t *testing.T, p *pack.Pack) {
			p.Rules[ruleIdx(t, *p, "match-instance-to-profile")].MaxMatches = ptr(5)
		}, "max_matches"},
		{"limits.max_matches above hard cap", func(t *testing.T, p *pack.Pack) { p.Limits.MaxMatches = pack.HardMaxMatches + 1 }, "limits.max_matches"},
		{"limits.max_rules zero", func(t *testing.T, p *pack.Pack) { p.Limits.MaxRules = 0 }, "limits.max_rules"},
		{"limits.max_intents above hard cap", func(t *testing.T, p *pack.Pack) { p.Limits.MaxIntents = pack.HardMaxIntents + 1 }, "limits.max_intents"},
		{"limits.max_for_each zero", func(t *testing.T, p *pack.Pack) { p.Limits.MaxForEach = 0 }, "limits.max_for_each"},
		{"limits.max_input_facts above hard cap", func(t *testing.T, p *pack.Pack) { p.Limits.MaxInputFacts = pack.HardMaxInputFacts + 1 }, "limits.max_input_facts"},
		{"limits.max_expression_depth above hard cap", func(t *testing.T, p *pack.Pack) { p.Limits.MaxExpressionDepth = pack.HardMaxExpressionDepth + 1 }, "limits.max_expression_depth"},
		{"more rules than limits.max_rules", func(t *testing.T, p *pack.Pack) { p.Limits.MaxRules = 3 }, "rules"},
		{"duplicate rule name", func(t *testing.T, p *pack.Pack) { p.Rules[1].Name = p.Rules[0].Name }, "duplicate rule name"},
		{"duplicate index name", func(t *testing.T, p *pack.Pack) { p.Indexes = append(p.Indexes, p.Indexes[0]) }, "duplicate index name"},
		{"duplicate input name", func(t *testing.T, p *pack.Pack) { p.Inputs[1].Name = p.Inputs[0].Name }, "duplicate input name"},
		{"duplicate output name", func(t *testing.T, p *pack.Pack) { p.Outputs = append(p.Outputs, p.Outputs[0]) }, "duplicate output name"},
		{"two explain rules for one admit rule", func(t *testing.T, p *pack.Pack) {
			dup := p.Rules[ruleIdx(t, *p, "explain-ec2-uses-profile")]
			dup.Name = "explain-again"
			p.Rules = append(p.Rules, dup)
		}, "both explain"},
		{"expression deeper than limit", func(t *testing.T, p *pack.Pack) {
			e := nested(p.Limits.MaxExpressionDepth + 1)
			p.Rules[0].Key = &e
		}, "max_expression_depth"},
		{"unanchored regex", func(t *testing.T, p *pack.Pack) {
			p.Rules[0].Key.Normalize = []pack.Normalizer{{Op: pack.NormRegexExtract, Pattern: "role/(.*)", Group: 1}}
		}, "anchored"},
		{"regex backreference is not RE2", func(t *testing.T, p *pack.Pack) {
			p.Rules[0].Key.Normalize = []pack.Normalizer{{Op: pack.NormRegexExtract, Pattern: `^(a)\1$`}}
		}, "RE2"},
		{"unknown normalizer", func(t *testing.T, p *pack.Pack) {
			p.Rules[0].Key.Normalize = []pack.Normalizer{{Op: "reverse"}}
		}, "unknown normalizer"},
		{"normalizer with stray argument", func(t *testing.T, p *pack.Pack) {
			p.Rules[0].Key.Normalize = []pack.Normalizer{{Op: pack.NormTrim, Arg: "x"}}
		}, "no arguments"},
		{"expression with two sources", func(t *testing.T, p *pack.Pack) { p.Rules[0].Key.Literal = str("x") }, "exactly one"},
		{"ref outside scope", func(t *testing.T, p *pack.Pack) { p.Rules[0].Key = &pack.Expr{Ref: "right.attributes.arn"} }, "not in scope"},
		{"truth ceiling above core", func(t *testing.T, p *pack.Pack) { p.TruthCeiling = pack.TruthLevelExact }, "core ceiling"},
		{"unknown truth ceiling", func(t *testing.T, p *pack.Pack) { p.TruthCeiling = "certain" }, "truth_ceiling"},
		{"output truth above pack ceiling", func(t *testing.T, p *pack.Pack) {
			p.TruthCeiling = pack.TruthLevelPartial
		}, "exceeds the pack truth_ceiling"},
		{"output truth exact", func(t *testing.T, p *pack.Pack) { p.Outputs[0].TruthLevel = pack.TruthLevelExact }, "exceeds"},
		{"unknown tie policy", func(t *testing.T, p *pack.Pack) { p.TiePolicy = "lexicographic" }, "tie_policy"},
		{"unknown conflict policy", func(t *testing.T, p *pack.Pack) { p.Indexes[0].ConflictPolicy = "last_writer_wins" }, "conflict_policy"},
		{"unknown scope", func(t *testing.T, p *pack.Pack) { p.Inputs[0].Scope = "global" }, "scope"},
		{"unknown rule kind", func(t *testing.T, p *pack.Pack) { p.Rules[0].Kind = "mutate" }, "rule kind"},
		{"stray field on rule kind", func(t *testing.T, p *pack.Pack) { p.Rules[0].Emit = []string{"x"} }, "must not set"},
		{"match names unknown index", func(t *testing.T, p *pack.Pack) { p.Rules[ruleIdx(t, *p, "match-instance-to-profile")].Index = "nope" }, "unknown index"},
		{"index not on extract rule", func(t *testing.T, p *pack.Pack) { p.Indexes[0].Rule = admit }, "extract_key"},
		{"output never emitted", func(t *testing.T, p *pack.Pack) {
			extra := p.Outputs[0]
			extra.Name = "orphan"
			p.Outputs = append(p.Outputs, extra)
		}, "not emitted"},
		{"retraction key missing", func(t *testing.T, p *pack.Pack) { p.Retraction.Key = nil }, "retraction.key"},
		{"no admit rule", func(t *testing.T, p *pack.Pack) {
			p.Rules = p.Rules[:3]
			p.Outputs = nil
		}, "admit"},
		{"retraction key reads right", func(t *testing.T, p *pack.Pack) {
			p.Retraction.Key = &pack.Expr{Ref: "right.attributes.arn"}
		}, "left refs only"},
		{"nested aggregates exceed the cost budget", func(t *testing.T, p *pack.Pack) {
			inner := pack.Predicate{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.attributes.x"}}
			for _, name := range []string{"c", "b", "a"} {
				inner = pack.Predicate{Op: pack.PredAggregate, Over: "left.attributes." + name, As: name + "x", Mode: pack.AggregateAll, Max: 16, Of: []pack.Predicate{inner}}
			}
			p.Rules[ruleIdx(t, *p, admit)].When = &inner
		}, "evaluations per candidate"},
		{"wide coalesce nesting exceeds the expression budget", func(t *testing.T, p *pack.Pack) {
			e := pack.Expr{Literal: str("leaf")}
			for i := 0; i < 3; i++ {
				branches := make([]pack.Expr, pack.HardMaxFanIn)
				for j := range branches {
					branches[j] = e
				}
				e = pack.Expr{Coalesce: branches}
			}
			p.Limits.MaxExpressionDepth = pack.HardMaxExpressionDepth
			p.Rules[0].Key = &e
		}, "nodes"},
		{"bad semver", func(t *testing.T, p *pack.Pack) { p.Metadata.Version = "v1" }, "version"},
		{"input bad schema_version", func(t *testing.T, p *pack.Pack) { p.Inputs[0].SchemaVersion = "v1.0" }, "schema_version"},
		{"edge forbids identity_keys", func(t *testing.T, p *pack.Pack) { p.Outputs[0].IdentityKeys = []string{"uid"} }, "forbids identity_keys"},
		{"node_properties identity_keys requires label", func(t *testing.T, p *pack.Pack) {
			p.Outputs = append(p.Outputs, pack.Output{
				Name: "np", Kind: pack.OutputNodeProperties,
				IdentityKeys: []string{"uid"},
				ID:           &pack.Expr{Ref: "left.attributes.arn"},
				Properties:   map[string]pack.Expr{"k": {Ref: "key"}},
			})
			p.Rules[ruleIdx(t, *p, "derive-ec2-uses-profile")].Emit = append(p.Rules[ruleIdx(t, *p, "derive-ec2-uses-profile")].Emit, "np")
		}, "identity_keys requires label"},
		{"node duplicate identity_keys", func(t *testing.T, p *pack.Pack) {
			p.Outputs = append(p.Outputs, pack.Output{
				Name: "nd", Kind: pack.OutputNode, Label: "CloudResource",
				IdentityKeys: []string{"uid", "uid"},
				ID:           &pack.Expr{Ref: "left.attributes.arn"},
			})
			p.Rules[ruleIdx(t, *p, "derive-ec2-uses-profile")].Emit = append(p.Rules[ruleIdx(t, *p, "derive-ec2-uses-profile")].Emit, "nd")
		}, "duplicate identity_key"},
		{"node composite identity_keys missing property", func(t *testing.T, p *pack.Pack) {
			p.Outputs = append(p.Outputs, pack.Output{
				Name: "nd", Kind: pack.OutputNode, Label: "Function",
				IdentityKeys: []string{"name", "path", "line_number"},
				ID:           &pack.Expr{Ref: "left.attributes.arn"},
				Properties:   map[string]pack.Expr{"name": {Ref: "key"}},
			})
			p.Rules[ruleIdx(t, *p, "derive-ec2-uses-profile")].Emit = append(p.Rules[ruleIdx(t, *p, "derive-ec2-uses-profile")].Emit, "nd")
		}, "must be set in properties"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, err := pack.Decode(readPilot(t, "ec2_uses_profile"))
			if err != nil {
				t.Fatal(err)
			}
			tc.mutate(t, &p)
			err = p.Validate()
			if err == nil {
				t.Fatal("Validate() error = nil, want non-nil")
			}
			if !errors.Is(err, pack.ErrInvalid) {
				t.Fatalf("Validate() error = %v, want errors.Is ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestValidateAcceptsBoundaryValues(t *testing.T) {
	t.Parallel()

	p, err := pack.Decode(readPilot(t, "ec2_uses_profile"))
	if err != nil {
		t.Fatal(err)
	}
	p.Limits = pack.Limits{
		MaxRules: pack.HardMaxRules, MaxMatches: pack.HardMaxMatches, MaxForEach: pack.HardMaxForEach,
		MaxIntents: pack.HardMaxIntents, MaxExpressionDepth: pack.HardMaxExpressionDepth, MaxInputFacts: pack.HardMaxInputFacts,
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate() at the hard caps error = %v, want nil", err)
	}
}

func TestCheckAnchoredRE2(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pattern string
		group   int
		ok      bool
	}{
		{`^arn:aws:iam::(\d+):role/(.+)$`, 2, true},
		{`^a$`, 0, true},
		{`arn:aws:iam::(\d+)`, 1, false}, // unanchored
		{`^arn:(.*)`, 1, false},          // no end anchor
		{`(.*)$`, 1, false},              // no start anchor
		{`^a$|^b$`, 0, false},            // anchors inside an alternation do not cover the whole input
		{`(?m)^a$`, 0, false},            // multiline anchors match per line
		{`^(?=a)a$`, 0, false},           // lookahead is not RE2
		{`^(a)\1$`, 0, false},            // backreference is not RE2
		{`^(a$`, 0, false},               // does not parse
		{`^(a)$`, 2, false},              // group out of range
		{``, 0, false},                   // blank
		{"^" + strings.Repeat("a", pack.HardMaxRegexLength) + "$", 0, false}, // too long
	}
	for _, tc := range tests {
		err := sdkpack.CheckAnchoredRE2(tc.pattern, tc.group)
		if (err == nil) != tc.ok {
			t.Errorf("CheckAnchoredRE2(%q, %d) error = %v, want ok=%v", tc.pattern, tc.group, err, tc.ok)
		}
	}
}
