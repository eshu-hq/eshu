// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

func lit(s string) *string { return &s }

func TestNormalizers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		expr   pack.Expr
		env    env
		want   string
		wantOK bool
	}{
		{"trim", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormTrim}}}, env{"v": "  x \n"}, "x", true},
		{"lower", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormLower}}}, env{"v": "AbC"}, "abc", true},
		{"upper", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormUpper}}}, env{"v": "AbC"}, "ABC", true},
		{"strip_prefix present", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormStripPrefix, Arg: "aws:"}}}, env{"v": "aws:tag"}, "tag", true},
		{"strip_prefix absent leaves value", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormStripPrefix, Arg: "aws:"}}}, env{"v": "tag"}, "tag", true},
		{"strip_prefix to empty is missing", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormStripPrefix, Arg: "aws:"}}}, env{"v": "aws:"}, "", false},
		{"arn_tail with path", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormARNTail}}}, env{"v": "arn:aws:iam::1:instance-profile/path/web"}, "web", true},
		{"arn_tail without path", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormARNTail}}}, env{"v": "arn:aws:s3:::bucket"}, "bucket", true},
		{"arn_tail rejects a non-arn", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormARNTail}}}, env{"v": "bucket"}, "", false},
		{"regex_extract group", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormRegexExtract, Pattern: `^arn:aws:iam::(\d+):role/(.+)$`, Group: 2}}}, env{"v": "arn:aws:iam::123:role/r"}, "r", true},
		{"regex_extract no match is missing", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormRegexExtract, Pattern: `^a(b)$`, Group: 1}}}, env{"v": "xyz"}, "", false},
		{"chain applies left to right", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormTrim}, {Op: pack.NormLower}, {Op: pack.NormStripPrefix, Arg: "x-"}}}, env{"v": " X-Name "}, "name", true},
		{"coalesce takes the first present branch", pack.Expr{Coalesce: []pack.Expr{{Ref: "missing"}, {Ref: "v"}, {Literal: lit("late")}}}, env{"v": "found"}, "found", true},
		{"coalesce with nothing present", pack.Expr{Coalesce: []pack.Expr{{Ref: "missing"}, {Ref: "also"}}}, env{}, "", false},
		{"coalesce skips an empty string", pack.Expr{Coalesce: []pack.Expr{{Ref: "e"}, {Ref: "v"}}}, env{"e": "", "v": "x"}, "x", true},
		{"literal", pack.Expr{Literal: lit("Allow")}, env{}, "Allow", true},
		{"empty literal is proven empty", pack.Expr{Literal: lit("")}, env{}, "", true},
		{"empty ref stays missing", pack.Expr{Ref: "e"}, env{"e": ""}, "", false},
		{"concat keeps an empty literal part", pack.Expr{Concat: []pack.Expr{{Literal: lit("443")}, {Literal: lit("-")}, {Literal: lit("")}}}, env{}, "443-", true},
		{"coalesce falls through to an empty literal", pack.Expr{Coalesce: []pack.Expr{{Ref: "missing"}, {Literal: lit("")}}}, env{}, "", true},
		{"missing ref", pack.Expr{Ref: "a.b"}, env{"a": map[string]any{}}, "", false},
		{"ref into a scalar", pack.Expr{Ref: "a.b"}, env{"a": "str"}, "", false},
		{"bool scalar", pack.Expr{Ref: "v"}, env{"v": true}, "true", true},
		{"int scalar", pack.Expr{Ref: "v"}, env{"v": 42}, "42", true},
		{"float scalar", pack.Expr{Ref: "v"}, env{"v": 1.5}, "1.5", true},
		{"json.Number scalar", pack.Expr{Ref: "v"}, env{"v": json.Number("7")}, "7", true},
		{"NaN is not a scalar", pack.Expr{Ref: "v"}, env{"v": math.NaN()}, "", false},
		{"Inf is not a scalar", pack.Expr{Ref: "v"}, env{"v": math.Inf(1)}, "", false},
		{"list is not a scalar", pack.Expr{Ref: "v"}, env{"v": []any{"a"}}, "", false},
		{"nil is not a scalar", pack.Expr{Ref: "v"}, env{"v": nil}, "", false},
		{"cidr_canonical masks ipv4 host bits", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormCIDRCanonical}}}, env{"v": "10.1.2.3/8"}, "10.0.0.0/8", true},
		{"cidr_canonical lowercases ipv6", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormCIDRCanonical}}}, env{"v": "2001:DB8::1/32"}, "2001:db8::/32", true},
		{"cidr_canonical rejects garbage", pack.Expr{Ref: "v", Normalize: []pack.Normalizer{{Op: pack.NormCIDRCanonical}}}, env{"v": "not-a-cidr"}, "", false},
		{"join_list sorts unique trimmed values", pack.Expr{JoinList: "v"}, env{"v": []any{"b", "a", "b", "  "}}, "a,b", true},
		{"join_list empty is missing", pack.Expr{JoinList: "v"}, env{"v": []any{}}, "", false},
		{"map_kv sorts key=value pairs", pack.Expr{MapKV: "v"}, env{"v": map[string]any{"tls": "1.2", "ssl": "1"}}, "ssl=1,tls=1.2", true},
		{"map_kv absent is missing", pack.Expr{MapKV: "v"}, env{}, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := evalExpr(tc.expr, tc.env, regexCache{})
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("evalExpr = (%q, %v), want (%q, %v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestStableID(t *testing.T) {
	t.Parallel()

	id := func(ns string, parts ...string) string {
		x := pack.Expr{StableID: &pack.StableID{Namespace: ns}}
		for _, p := range parts {
			x.StableID.Parts = append(x.StableID.Parts, pack.Expr{Literal: lit(p)})
		}
		got, ok := evalExpr(x, env{}, regexCache{})
		if !ok {
			t.Fatalf("stable_id(%q,%v) unresolved", ns, parts)
		}
		return got
	}
	first, second := id("ns", "a", "b"), id("ns", "a", "b")
	if first != second {
		t.Error("stable_id is not deterministic")
	}
	for name, other := range map[string]string{
		"different namespace": id("other", "a", "b"),
		"different part":      id("ns", "a", "c"),
		"shifted boundary":    id("ns", "ab", ""[:0]+"c"),
		"extra part":          id("ns", "a", "b", "c"),
	} {
		if other == id("ns", "a", "b") {
			t.Errorf("%s collides with the base identity", name)
		}
	}
	if id("ns", "ab", "c") == id("ns", "a", "bc") {
		t.Error("part boundaries are ambiguous: (ab,c) == (a,bc)")
	}
	missing := pack.Expr{StableID: &pack.StableID{Namespace: "ns", Parts: []pack.Expr{{Ref: "nope"}}}}
	if _, ok := evalExpr(missing, env{}, regexCache{}); ok {
		t.Error("stable_id with an unresolved part must not resolve")
	}

	emptyFieldRef := pack.Expr{StableID: &pack.StableID{
		Namespace: "ns",
		Fields: map[string]pack.Expr{
			"account_id": {Ref: "account_id"},
			"cidr":       {Literal: lit("10.0.0.0/8")},
		},
	}}
	if got, ok := evalExpr(emptyFieldRef, env{"account_id": ""}, regexCache{}); ok {
		t.Errorf("stable_id.fields with empty string ref resolved to %q, want unresolved", got)
	}

	provenEmptyField := pack.Expr{StableID: &pack.StableID{
		Namespace: "ns",
		Fields: map[string]pack.Expr{
			"port": {Coalesce: []pack.Expr{{Ref: "port"}, {Literal: lit("")}}},
			"cidr": {Literal: lit("10.0.0.0/8")},
		},
	}}
	if got, ok := evalExpr(provenEmptyField, env{}, regexCache{}); !ok || got == "" {
		t.Errorf("stable_id.fields with proven empty literal = (%q, %v), want resolved", got, ok)
	}

	r := &run{p: pack.Pack{TruthCeiling: pack.TruthLevelDerived}}
	c := &candidate{
		scope: env{"uid": "", "valid": "node-1"},
		d:     &Decision{TruthLevel: pack.TruthLevelDerived},
		match: matchRecord{left: record{fact: &Fact{}}},
	}
	nodeOut := pack.Output{
		Kind:  pack.OutputNode,
		Label: "CidrBlock",
		ID:    &pack.Expr{Ref: "uid"},
	}
	if _, ok := r.render(c, nodeOut); ok {
		t.Error("node output with empty string ref ID must not render")
	}
	edgeOut := pack.Output{
		Kind:  pack.OutputEdge,
		Label: "ALLOWS",
		From:  &pack.Expr{Ref: "valid"},
		To:    &pack.Expr{Ref: "uid"},
	}
	if _, ok := r.render(c, edgeOut); ok {
		t.Error("edge output with empty string ref endpoint must not render")
	}
}

func TestTriLogic(t *testing.T) {
	t.Parallel()

	T, F, U := triTrue, triFalse, triUnknown
	for _, tc := range []struct {
		in       []tri
		all, any tri
	}{
		{[]tri{T, T}, T, T},
		{[]tri{T, F}, F, T},
		{[]tri{T, U}, U, T},
		{[]tri{F, U}, F, U},
		{[]tri{U, U}, U, U},
		{[]tri{F, F}, F, F},
	} {
		if got := allOf(tc.in); got != tc.all {
			t.Errorf("allOf(%v) = %v, want %v", tc.in, got, tc.all)
		}
		if got := anyOf(tc.in); got != tc.any {
			t.Errorf("anyOf(%v) = %v, want %v", tc.in, got, tc.any)
		}
	}
	if T.not() != F || F.not() != T || U.not() != U {
		t.Error("not() is wrong for the three-valued logic")
	}
}

func TestPredListEmptyDistinguishesAbsenceFromUnreadablePath(t *testing.T) {
	t.Parallel()

	pr := pack.Predicate{Op: pack.PredListEmpty, Over: "volume.attributes.attachments"}
	tests := []struct {
		name string
		env  env
		want tri
	}{
		{"empty slice is true", env{"volume": map[string]any{"attributes": map[string]any{"attachments": []any{}}}}, triTrue},
		{"non-empty slice is false", env{"volume": map[string]any{"attributes": map[string]any{"attachments": []any{"a"}}}}, triFalse},
		{"proven absent leaf key is true", env{"volume": map[string]any{"attributes": map[string]any{}}}, triTrue},
		{"explicit nil leaf value is true", env{"volume": map[string]any{"attributes": map[string]any{"attachments": nil}}}, triTrue},
		{"absent root is true", env{}, triTrue},
		{"non-object intermediate segment is unknown", env{"volume": map[string]any{"attributes": "corrupt"}}, triUnknown},
		{"nil intermediate segment is unknown", env{"volume": map[string]any{"attributes": nil}}, triUnknown},
		{"scalar root is unknown", env{"volume": 42}, triUnknown},
		{"non-list leaf scalar is unknown", env{"volume": map[string]any{"attributes": map[string]any{"attachments": "not-a-list"}}}, triUnknown},
		{"non-list leaf map is unknown", env{"volume": map[string]any{"attributes": map[string]any{"attachments": map[string]any{}}}}, triUnknown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := evalPredicate(pr, tc.env, regexCache{}); got != tc.want {
				t.Fatalf("evalPredicate(PredListEmpty) = %v, want %v", got, tc.want)
			}
		})
	}
}
