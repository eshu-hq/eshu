// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator_test

import (
	"os"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
)

func ptr[T any](v T) *T { return &v }

func loadPilot(t *testing.T, name string) pack.Pack {
	t.Helper()
	data, err := os.ReadFile("../testdata/aws/" + name + ".yaml")
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Decode(data)
	if err != nil {
		t.Fatalf("Decode(%s) error = %v", name, err)
	}
	return p
}

func fact(kind, scope, id string, attrs map[string]any) evaluator.Fact {
	return evaluator.Fact{ID: id, Kind: kind, ScopeID: scope, Attributes: attrs}
}

func mustEvaluate(t *testing.T, p pack.Pack, facts []evaluator.Fact) evaluator.Result {
	t.Helper()
	res, err := evaluator.Evaluate(p, facts)
	if err != nil {
		t.Fatalf("Evaluate() error = %v", err)
	}
	return res
}

// states maps each decision's left fact ID (plus ".<right>" when present) to its state.
func states(res evaluator.Result) map[string]model.CandidateState {
	out := map[string]model.CandidateState{}
	for _, d := range res.Decisions {
		key := d.LeftFactID
		if d.RightFactID != "" {
			key += "->" + d.RightFactID
		}
		out[key] = d.State
	}
	return out
}

func intentsOfKind(res evaluator.Result, kind evaluator.IntentKind) []evaluator.Intent {
	var out []evaluator.Intent
	for _, in := range res.Intents {
		if in.Kind == kind {
			out = append(out, in)
		}
	}
	return out
}

func decisionByLeft(t *testing.T, res evaluator.Result, left string) evaluator.Decision {
	t.Helper()
	i := slices.IndexFunc(res.Decisions, func(d evaluator.Decision) bool { return d.LeftFactID == left })
	if i < 0 {
		t.Fatalf("no decision for left fact %q in %+v", left, res.Decisions)
	}
	return res.Decisions[i]
}

const (
	profileARN  = "arn:aws:iam::111122223333:instance-profile/web"
	instanceARN = "arn:aws:ec2:us-east-1:111122223333:instance/i-1"
)

func instance(scope, id string, extra map[string]any) evaluator.Fact {
	attrs := map[string]any{"arn": instanceARN, "iam_instance_profile_arn": profileARN}
	for k, v := range extra {
		attrs[k] = v
	}
	return fact("aws_ec2_instance", scope, id, attrs)
}

func profile(scope, id string) evaluator.Fact {
	return fact("aws_iam_instance_profile", scope, id, map[string]any{"arn": profileARN, "roles": []any{}})
}
