// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluator_test

import (
	"fmt"
	"math"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/model"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
)

func dev(encrypted any, kms any) map[string]any {
	d := map[string]any{}
	if encrypted != nil {
		d["encrypted"] = encrypted
	}
	if kms != nil {
		d["kms_key_id"] = kms
	}
	return d
}

const key1 = "arn:aws:kms:us-east-1:1:key/1"

// TestKMSPostureAggregateFailsClosed is the rollup contract: the posture is
// claimed only when every device is proven encrypted with a KMS key. Missing,
// unparseable, empty, and over-bound evidence must never read as compliant.
func TestKMSPostureAggregateFailsClosed(t *testing.T) {
	t.Parallel()

	many := make([]any, 17) // the pilot pack bounds the rollup at 16 devices
	for i := range many {
		many[i] = dev(true, key1)
	}
	tests := []struct {
		name       string
		devices    any // nil removes the attribute
		want       model.CandidateState
		wantReason string
	}{
		{"every device encrypted with a kms key", []any{dev(true, key1), dev("true", key1)}, model.CandidateStateAdmitted, evaluator.ReasonAdmitted},
		{"one unencrypted device", []any{dev(true, key1), dev(false, nil)}, model.CandidateStateRejected, evaluator.ReasonPredicateFalse},
		{"encrypted but no kms key is not proven kms-encrypted", []any{dev(true, nil)}, model.CandidateStateRejected, evaluator.ReasonPredicateFalse},
		{"encrypted with an empty kms key is not proven either", []any{dev(true, "")}, model.CandidateStateRejected, evaluator.ReasonPredicateFalse},
		{"kms key present but not a scalar", []any{dev(true, []any{"k"})}, model.CandidateStateMissingEvidence, evaluator.ReasonPredicateUnknown},
		{"unparseable encrypted flag", []any{dev(true, key1), dev("maybe", key1)}, model.CandidateStateMissingEvidence, evaluator.ReasonPredicateUnknown},
		{"encrypted flag absent on one device", []any{dev(true, key1), dev(nil, key1)}, model.CandidateStateMissingEvidence, evaluator.ReasonPredicateUnknown},
		{"a proven false outweighs an unknown device", []any{dev("maybe", key1), dev(false, key1)}, model.CandidateStateRejected, evaluator.ReasonPredicateFalse},
		{"empty device list proves nothing", []any{}, model.CandidateStateMissingEvidence, evaluator.ReasonPredicateUnknown},
		{"device list absent", nil, model.CandidateStateMissingEvidence, evaluator.ReasonPredicateUnknown},
		{"device list is not a list", "i-am-a-string", model.CandidateStateMissingEvidence, evaluator.ReasonPredicateUnknown},
		{"list longer than the rollup bound", many, model.CandidateStateMissingEvidence, evaluator.ReasonPredicateUnknown},
		{"device that is not an object", []any{"sda1"}, model.CandidateStateMissingEvidence, evaluator.ReasonPredicateUnknown},
	}
	p := loadPilot(t, "ec2_block_device_kms_posture")
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			attrs := map[string]any{"arn": instanceARN}
			if tc.devices != nil {
				attrs["block_devices"] = tc.devices
			}
			res := mustEvaluate(t, p, []evaluator.Fact{fact("aws_ec2_instance", "acct", "i-1", attrs)})
			d := decisionByLeft(t, res, "i-1")
			if d.State != tc.want || d.Reason != tc.wantReason {
				t.Fatalf("decision = %s/%s, want %s/%s", d.State, d.Reason, tc.want, tc.wantReason)
			}
			findings := intentsOfKind(res, evaluator.IntentFinding)
			if (len(findings) == 1) != (tc.want == model.CandidateStateAdmitted) {
				t.Fatalf("findings = %d for state %s: a posture finding may exist only when admitted", len(findings), d.State)
			}
			if len(findings) == 1 && findings[0].Properties["posture"] != "kms_encrypted" {
				t.Errorf("finding properties = %v", findings[0].Properties)
			}
		})
	}
}

func TestExternalPrincipalGrantAnyAggregate(t *testing.T) {
	t.Parallel()

	stmt := func(effect string, principal any) map[string]any {
		s := map[string]any{"effect": effect}
		if principal != nil {
			s["principal_account_id"] = principal
		}
		return s
	}
	tests := []struct {
		name       string
		statements any
		want       model.CandidateState
	}{
		{"allow to another account", []any{stmt("Allow", "999999999999")}, model.CandidateStateAdmitted},
		{"allow to the same account only", []any{stmt("Allow", "111122223333")}, model.CandidateStateRejected},
		{"deny to another account", []any{stmt("Deny", "999999999999")}, model.CandidateStateRejected},
		{"a proven external grant outweighs an unreadable statement", []any{stmt("Allow", nil), stmt("Allow", "999999999999")}, model.CandidateStateAdmitted},
		{"an unreadable statement with no proof stays unknown", []any{stmt("Allow", nil), stmt("Allow", "111122223333")}, model.CandidateStateMissingEvidence},
		{"no statements", []any{}, model.CandidateStateMissingEvidence},
		{"numeric principal ids compare as strings", []any{stmt("Allow", 999999999999.0)}, model.CandidateStateAdmitted},
	}
	p := loadPilot(t, "s3_external_principal_grant")
	bucket := fact("aws_s3_bucket", "acct", "b-1", map[string]any{"arn": "arn:aws:s3:::data"})
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			policy := fact("aws_s3_bucket_policy", "acct", "pol-1", map[string]any{
				"bucket_arn": "arn:aws:s3:::data", "account_id": "111122223333", "statements": tc.statements,
			})
			res := mustEvaluate(t, p, []evaluator.Fact{policy, bucket})
			if got := decisionByLeft(t, res, "pol-1").State; got != tc.want {
				t.Fatalf("state = %s, want %s", got, tc.want)
			}
			findings := intentsOfKind(res, evaluator.IntentFinding)
			if (len(findings) == 1) != (tc.want == model.CandidateStateAdmitted) {
				t.Fatalf("findings = %d for state %s", len(findings), tc.want)
			}
			if len(findings) == 1 && (findings[0].Label != "s3_external_principal_grant" || findings[0].Properties["bucket_arn"] != "arn:aws:s3:::data") {
				t.Errorf("finding = %+v", findings[0])
			}
		})
	}
}

func TestAggregateNoneModeAndNot(t *testing.T) {
	t.Parallel()

	// "none of the devices is unencrypted" built from the pilot by swapping the mode.
	p := loadPilot(t, "ec2_block_device_kms_posture")
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindAdmit {
			w := *p.Rules[i].When
			w.Mode = pack.AggregateNone
			w.Of = []pack.Predicate{{Op: pack.PredNot, Of: []pack.Predicate{{Op: pack.PredIsTrue, Left: &pack.Expr{Ref: "device.encrypted"}}}}}
			p.Rules[i].When = &w
		}
	}
	for _, tc := range []struct {
		devices []any
		want    model.CandidateState
	}{
		{[]any{dev(true, key1), dev(true, key1)}, model.CandidateStateAdmitted},
		{[]any{dev(true, key1), dev(false, key1)}, model.CandidateStateRejected},
		{[]any{dev(true, key1), dev("maybe", key1)}, model.CandidateStateMissingEvidence},
	} {
		attrs := map[string]any{"arn": instanceARN, "block_devices": tc.devices}
		res := mustEvaluate(t, p, []evaluator.Fact{fact("aws_ec2_instance", "acct", "i-1", attrs)})
		if got := decisionByLeft(t, res, "i-1").State; got != tc.want {
			t.Errorf("devices %v: state = %s, want %s", fmt.Sprint(tc.devices), got, tc.want)
		}
	}
}

// existsPack returns the ec2_uses_profile pilot with its admit condition
// replaced by the given predicate, so each case isolates one exists shape.
func existsPack(t *testing.T, when pack.Predicate) pack.Pack {
	t.Helper()
	p := loadPilot(t, "ec2_uses_profile")
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindAdmit {
			w := when
			p.Rules[i].When = &w
		}
	}
	return p
}

func notExists(x pack.Expr) pack.Predicate {
	return pack.Predicate{Op: pack.PredNot, Of: []pack.Predicate{{Op: pack.PredExists, Left: &x}}}
}

// TestNotExistsKeepsUnreadableEvidenceUnknown pins the fail-closed contract for
// exists when a normalizer or coalesce is attached: an unreadable path is
// unknown, so not(exists(...)) never admits on it. Only proven absence admits.
func TestNotExistsKeepsUnreadableEvidenceUnknown(t *testing.T) {
	t.Parallel()

	trim := []pack.Normalizer{{Op: pack.NormTrim}}
	ref := func(path string) pack.Expr { return pack.Expr{Ref: path, Normalize: trim} }
	nonScalar, nilValue, nan := map[string]any{"kms": []any{"k"}}, map[string]any{"kms": nil}, map[string]any{"kms": math.NaN()}
	nonObjectParent := map[string]any{"device": "sda1"}
	viaRef := ref("left.attributes.kms")
	viaDevice := ref("left.attributes.device.kms")
	viaCoalesce := pack.Expr{Coalesce: []pack.Expr{{Ref: "left.attributes.absent"}, {Ref: "left.attributes.kms"}, {Ref: "left.attributes.device.kms"}}}
	viaCoalesceNormalized := pack.Expr{Coalesce: []pack.Expr{{Ref: "left.attributes.kms"}}, Normalize: trim}
	for _, tc := range []struct {
		name  string
		x     pack.Expr
		extra map[string]any
	}{
		{"ref|trim on a non-scalar value", viaRef, nonScalar},
		{"ref|trim on nil", viaRef, nilValue},
		{"ref|trim on NaN", viaRef, nan},
		{"ref|trim through a non-object parent", viaDevice, nonObjectParent},
		{"coalesce on a non-scalar value", viaCoalesce, nonScalar},
		{"coalesce on nil", viaCoalesce, nilValue},
		{"coalesce on NaN", viaCoalesce, nan},
		{"coalesce through a non-object parent", viaCoalesce, nonObjectParent},
		{"coalesce|trim on a non-scalar value", viaCoalesceNormalized, nonScalar},
		{"coalesce|trim on nil", viaCoalesceNormalized, nilValue},
		{"coalesce|trim on NaN", viaCoalesceNormalized, nan},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := mustEvaluate(t, existsPack(t, notExists(tc.x)), []evaluator.Fact{instance("acct", "inst-1", tc.extra), profile("acct", "prof-1")})
			d := decisionByLeft(t, res, "inst-1")
			if d.State == model.CandidateStateAdmitted {
				t.Fatalf("not(exists(%s)) admitted on unreadable evidence %v", tc.name, tc.extra)
			}
			if d.State != model.CandidateStateMissingEvidence || d.Reason != evaluator.ReasonPredicateUnknown {
				t.Fatalf("decision = %s/%s, want missing_evidence/predicate_unknown", d.State, d.Reason)
			}
		})
	}

	t.Run("proven absence admits and proven presence rejects", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			x     pack.Expr
			extra map[string]any
			want  model.CandidateState
		}{
			{"absent ref", ref("left.attributes.kms"), nil, model.CandidateStateAdmitted},
			{"blank ref normalizes to nothing", ref("left.attributes.kms"), map[string]any{"kms": "   "}, model.CandidateStateAdmitted},
			{"present ref", ref("left.attributes.kms"), map[string]any{"kms": " k "}, model.CandidateStateRejected},
			{"all coalesce branches absent", pack.Expr{Coalesce: []pack.Expr{{Ref: "left.attributes.a"}, {Ref: "left.attributes.b"}}}, nil, model.CandidateStateAdmitted},
			{"present branch outweighs an unreadable one", pack.Expr{Coalesce: []pack.Expr{{Ref: "left.attributes.kms"}, {Ref: "left.attributes.a"}}}, map[string]any{"kms": "k", "a": []any{"x"}}, model.CandidateStateRejected},
			{"unparseable normalizer result is unknown", pack.Expr{Ref: "left.attributes.kms", Normalize: []pack.Normalizer{{Op: pack.NormARNTail}}}, map[string]any{"kms": "not-an-arn"}, model.CandidateStateMissingEvidence},
		} {
			res := mustEvaluate(t, existsPack(t, notExists(tc.x)), []evaluator.Fact{instance("acct", "inst-1", tc.extra), profile("acct", "prof-1")})
			if got := decisionByLeft(t, res, "inst-1").State; got != tc.want {
				t.Errorf("%s: state = %s, want %s", tc.name, got, tc.want)
			}
		}
	})

	t.Run("inside all_of an unreadable exists is missing evidence not rejected", func(t *testing.T) {
		t.Parallel()
		when := pack.Predicate{Op: pack.PredAllOf, Of: []pack.Predicate{
			{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.attributes.arn"}},
			{Op: pack.PredExists, Left: &pack.Expr{Ref: "left.attributes.kms", Normalize: trim}},
		}}
		res := mustEvaluate(t, existsPack(t, when), []evaluator.Fact{instance("acct", "inst-1", map[string]any{"kms": []any{"k"}}), profile("acct", "prof-1")})
		if d := decisionByLeft(t, res, "inst-1"); d.State != model.CandidateStateMissingEvidence {
			t.Fatalf("state = %s, want missing_evidence", d.State)
		}
	})
}
